"""End-user key withdrawal and freshness through the real JWT verifier."""

from __future__ import annotations

import asyncio
import json
from collections.abc import Iterator
from typing import Any

import httpx
import jwt
import pytest
from cryptography.hazmat.primitives.serialization import load_pem_public_key
from fastapi import FastAPI
from pydantic import ValidationError
from starlette.testclient import TestClient

from server.auth import end_user_keys, routes
from server.auth.jwt import AuthUnavailable, TokenError, verify_token
from server.settings import Settings, settings
from server.settings.catalog import AuthSettings
from tests import end_user_issuer
from tests.unit.clock_fake import ManualClock

_PRIVATE, _PUBLIC = end_user_issuer.new_key()
_JWK = json.loads(jwt.algorithms.RSAAlgorithm.to_jwk(load_pem_public_key(_PUBLIC.encode())))
_JWK.update(kid=end_user_issuer.KID, alg="RS256", use="sig")
_URL = "https://issuer.example/jwks"


@pytest.fixture
def clock(monkeypatch: pytest.MonkeyPatch) -> ManualClock:
    value = ManualClock(t=100.0)
    monkeypatch.setattr(end_user_keys, "_now", value.monotonic)
    return value


@pytest.fixture
def answers(monkeypatch: pytest.MonkeyPatch) -> Iterator[list[httpx.Response]]:
    responses: list[httpx.Response] = []
    real_client = httpx.AsyncClient

    def handler(request: httpx.Request) -> httpx.Response:
        assert str(request.url) == _URL
        return responses.pop(0)

    monkeypatch.setattr(
        end_user_keys.httpx,
        "AsyncClient",
        lambda **kwargs: real_client(transport=httpx.MockTransport(handler), **kwargs),
    )
    monkeypatch.setattr(
        settings,
        "jwt_end_user_issuers_json",
        end_user_issuer.issuers_setting(_PUBLIC, keys={}, jwks_url=_URL),
    )
    end_user_keys.clear()
    try:
        yield responses
        assert responses == []
    finally:
        end_user_keys.clear()


def _refresh(answers: list[httpx.Response], response: httpx.Response) -> None:
    answers.append(response)
    asyncio.run(end_user_keys.refresh())


def _good() -> httpx.Response:
    return httpx.Response(200, json={"keys": [_JWK]})


def _token(**claims: Any) -> str:
    return end_user_issuer.mint("acme", "alice", private_pem=_PRIVATE, **claims)


@pytest.mark.parametrize("refreshes", [1, 2])
def test_empty_jwks_withdraws_the_key_used_by_fresh_tokens(
    answers: list[httpx.Response],
    refreshes: int,
) -> None:
    _refresh(answers, _good())
    assert verify_token(_token()).subject == "user:alice"
    for _ in range(refreshes):
        _refresh(answers, httpx.Response(200, json={"keys": []}))
        assert end_user_keys.loaded(end_user_issuer.ISSUER)
        assert end_user_keys.key(end_user_issuer.ISSUER, end_user_issuer.KID) is None
        with pytest.raises(TokenError, match="not a key") as refused:
            verify_token(_token())
        assert not isinstance(refused.value, AuthUnavailable)


def test_empty_first_jwks_loads_a_snapshot_without_trusting_a_key(
    answers: list[httpx.Response],
) -> None:
    _refresh(answers, httpx.Response(200, json={"keys": []}))
    assert end_user_keys.loaded(end_user_issuer.ISSUER)
    with pytest.raises(TokenError, match="not a key") as refused:
        verify_token(_token())
    assert not isinstance(refused.value, AuthUnavailable)


@pytest.mark.parametrize(
    "failure",
    [
        httpx.Response(500),
        httpx.Response(200, content="not JSON"),
        httpx.Response(200, json={}),
        httpx.Response(200, json={"keys": None}),
        httpx.Response(200, json={"keys": {}}),
        httpx.Response(200, json={"keys": ["not a JWK"]}),
    ],
    ids=["http-error", "invalid-json", "missing-keys", "null-keys", "object-keys", "bad-jwk"],
)
def test_failed_refreshes_do_not_extend_the_last_successful_snapshot(
    answers: list[httpx.Response],
    clock: ManualClock,
    failure: httpx.Response,
) -> None:
    _refresh(answers, _good())
    clock.advance(300.0)
    _refresh(answers, failure)
    assert verify_token(_token()).subject == "user:alice"
    clock.advance(300.0)
    _refresh(answers, failure)
    assert verify_token(_token()).subject == "user:alice"
    clock.advance(0.01)
    with pytest.raises(AuthUnavailable, match="stale"):
        verify_token(_token())
    _refresh(answers, _good())
    assert verify_token(_token()).subject == "user:alice"


def test_successful_refresh_starts_a_new_freshness_window(
    answers: list[httpx.Response],
    clock: ManualClock,
) -> None:
    _refresh(answers, _good())
    clock.advance(500.0)
    _refresh(answers, _good())
    clock.advance(500.0)
    assert verify_token(_token()).subject == "user:alice"
    clock.advance(100.01)
    with pytest.raises(AuthUnavailable, match="stale"):
        verify_token(_token())


def test_failed_refresh_after_withdrawal_cannot_restore_the_old_key(
    answers: list[httpx.Response],
    clock: ManualClock,
) -> None:
    _refresh(answers, _good())
    _refresh(answers, httpx.Response(200, json={"keys": []}))
    _refresh(answers, httpx.Response(500))
    with pytest.raises(TokenError, match="not a key"):
        verify_token(_token())
    clock.advance(600.01)
    with pytest.raises(AuthUnavailable, match="stale"):
        verify_token(_token())


def test_inline_key_does_not_depend_on_jwks_freshness(
    answers: list[httpx.Response],
    clock: ManualClock,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    _refresh(answers, _good())
    clock.advance(600.01)
    monkeypatch.setattr(
        settings,
        "jwt_end_user_issuers_json",
        end_user_issuer.issuers_setting(_PUBLIC, jwks_url=_URL),
    )
    assert verify_token(_token()).subject == "user:alice"


def test_jwks_stale_limit_controls_when_authentication_is_refused(
    answers: list[httpx.Response],
    clock: ManualClock,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    monkeypatch.setattr(settings, "jwt_end_user_jwks_max_stale_seconds", 900.0)
    _refresh(answers, _good())
    clock.advance(600.01)
    assert verify_token(_token()).subject == "user:alice"
    clock.advance(300.0)
    with pytest.raises(AuthUnavailable, match="stale"):
        verify_token(_token())


def test_each_issuer_has_its_own_freshness_window(
    answers: list[httpx.Response],
    clock: ManualClock,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    _refresh(answers, _good())
    clock.advance(600.01)
    issuers = json.loads(settings.jwt_end_user_issuers_json)
    issuers["second"] = issuers[end_user_issuer.ISSUER]
    monkeypatch.setattr(settings, "jwt_end_user_issuers_json", json.dumps(issuers))
    answers.append(_good())
    asyncio.run(end_user_keys._fetch("second", _URL))
    assert verify_token(_token(iss="second")).subject == "user:alice"
    with pytest.raises(AuthUnavailable, match="stale"):
        verify_token(_token())


def test_network_timeout_does_not_renew_the_snapshot(
    answers: list[httpx.Response],
    clock: ManualClock,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    _refresh(answers, _good())

    class Unreachable:
        async def __aenter__(self) -> Unreachable:
            raise httpx.ReadTimeout("the issuer did not respond")

        async def __aexit__(self, *_args: Any) -> None:
            return None

    monkeypatch.setattr(end_user_keys.httpx, "AsyncClient", lambda **kwargs: Unreachable())
    clock.advance(300.0)
    asyncio.run(end_user_keys.refresh())
    assert verify_token(_token()).subject == "user:alice"
    clock.advance(300.01)
    asyncio.run(end_user_keys.refresh())
    with pytest.raises(AuthUnavailable, match="stale"):
        verify_token(_token())


def test_failed_first_refresh_still_refuses_authentication(
    answers: list[httpx.Response],
) -> None:
    _refresh(answers, httpx.Response(500))
    assert not end_user_keys.loaded(end_user_issuer.ISSUER)
    with pytest.raises(AuthUnavailable, match="not fetched"):
        verify_token(_token())


def test_http_authentication_distinguishes_staleness_from_withdrawal(
    answers: list[httpx.Response],
    clock: ManualClock,
) -> None:
    app = FastAPI()
    routes.attach(app)
    with TestClient(app) as client:

        def whoami() -> httpx.Response:
            return client.get("/v1/whoami", headers={"Authorization": f"Bearer {_token()}"})

        _refresh(answers, _good())
        assert whoami().json()["authenticated"] is True
        clock.advance(600.01)
        unavailable = whoami()
        assert unavailable.status_code == 503
        assert unavailable.headers["Retry-After"] == "5"
        assert unavailable.json()["detail"]["code"] == "AUTH_UNAVAILABLE"
        _refresh(answers, _good())
        assert whoami().json()["authenticated"] is True
        _refresh(answers, httpx.Response(200, json={"keys": []}))
        withdrawn = whoami()
        assert withdrawn.status_code == 200
        assert withdrawn.json()["authenticated"] is False
        assert "not a key" in withdrawn.json()["reason"]


@pytest.mark.parametrize("value", [0.0, -1.0, float("inf"), float("nan")])
def test_jwks_stale_limit_is_positive_and_finite(value: float) -> None:
    with pytest.raises(ValidationError, match="jwt_end_user_jwks_max_stale_seconds"):
        AuthSettings(jwt_end_user_jwks_max_stale_seconds=value)


@pytest.mark.parametrize("limit", [299.0, 300.0])
def test_jwks_stale_limit_exceeds_the_refresh_interval(limit: float) -> None:
    with pytest.raises(ValidationError, match="JWKS_MAX_STALE_SECONDS"):
        AuthSettings(jwt_end_user_jwks_max_stale_seconds=limit)


def test_jwks_stale_limit_reads_the_environment(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv("LOOM_JWT_END_USER_JWKS_MAX_STALE_SECONDS", "1200")
    assert Settings(_env_file=None).jwt_end_user_jwks_max_stale_seconds == 1200.0  # type: ignore[call-arg]


def test_jwks_stale_limit_defaults_to_ten_minutes() -> None:
    assert AuthSettings().jwt_end_user_jwks_max_stale_seconds == 600.0
