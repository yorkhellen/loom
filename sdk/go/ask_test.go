package loom

import (
	"context"
	"reflect"
	"testing"
)

func TestAskSendsTheQueryAndReturnsTheAnswer(t *testing.T) {
	srv, rec := fakeServer(t, 200, `{
		"answer":"Deploys run Tuesday and Thursday only.",
		"abstain":false,
		"memory_keys":["deploy_window","freeze"],
		"results":[
			{"memory_key":"deploy_window","memory_type":"semantic","content_excerpt":"Deploys run Tue and Thu only.","distance":0.1,"similarity":0.9,"version":7},
			{"memory_key":"freeze","memory_type":"semantic","content_excerpt":"No deploys in December.","distance":0.4,"similarity":0.6}
		]
	}`, nil)

	out, err := newClient(srv).Ask(context.Background(), "when can I deploy?", &AskOptions{TopK: 2, Tags: []string{"ops"}, MaxAnswerChars: 200})
	if err != nil {
		t.Fatal(err)
	}

	if rec.path != "/v1/memory.ask" {
		t.Errorf("path = %s", rec.path)
	}
	assertBody(t, rec, map[string]any{
		"org": "acme", "namespace": "support", "agent": "assistant",
		"query": "when can I deploy?", "top_k": float64(2), "tags": []any{"ops"}, "max_answer_chars": float64(200),
	})
	if out.Answer != "Deploys run Tuesday and Thursday only." {
		t.Errorf("answer = %q", out.Answer)
	}
	if out.Abstain {
		t.Errorf("abstain = true, want false")
	}
	wantKeys := []string{"deploy_window", "freeze"}
	if !reflect.DeepEqual(out.MemoryKeys, wantKeys) {
		t.Errorf("memory_keys = %v, want %v", out.MemoryKeys, wantKeys)
	}
	want := []SearchHit{
		{MemoryKey: "deploy_window", MemoryType: "semantic", ContentExcerpt: "Deploys run Tue and Thu only.", Similarity: 0.9, Version: 7},
		{MemoryKey: "freeze", MemoryType: "semantic", ContentExcerpt: "No deploys in December.", Similarity: 0.6},
	}
	if !reflect.DeepEqual(out.Results, want) {
		t.Errorf("results\n got: %+v\nwant: %+v", out.Results, want)
	}
}

func TestAskReturnsTheAbstentionAndTheDegradedNotes(t *testing.T) {
	srv, _ := fakeServer(t, 200, `{
		"answer":null,"abstain":true,"abstain_reason":"the memories do not say",
		"memory_keys":[],"results":[],
		"degraded":["memory.search: read_your_writes_unchecked (Timeout)"]
	}`, nil)

	out, err := newClient(srv).Ask(context.Background(), "who leads on-call?", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Abstain {
		t.Errorf("abstain = false, want true")
	}
	if out.Answer != "" {
		t.Errorf("answer = %q, want blank on an abstention", out.Answer)
	}
	if out.AbstainReason != "the memories do not say" {
		t.Errorf("abstain_reason = %q", out.AbstainReason)
	}
	want := []string{"memory.search: read_your_writes_unchecked (Timeout)"}
	if !reflect.DeepEqual(out.Degraded, want) {
		t.Errorf("degraded\n got: %v\nwant: %v", out.Degraded, want)
	}
}

func TestAskWithoutOptionsSendsOnlyTheQuery(t *testing.T) {
	srv, rec := fakeServer(t, 200, `{"answer":null,"abstain":true,"memory_keys":[],"results":[]}`, nil)

	if _, err := New(Config{BaseURL: srv.URL, Org: "acme", Namespace: "support"}).Ask(context.Background(), "deploys", nil); err != nil {
		t.Fatal(err)
	}
	// No agent bound: the server's default reads every agent's rows.
	assertBody(t, rec, map[string]any{"org": "acme", "namespace": "support", "query": "deploys"})
}

func TestAskRetrievalOnlyReturnsTheMemories(t *testing.T) {
	srv, rec := fakeServer(t, 200, `{
		"answer":null,"abstain":false,"memory_keys":[],
		"results":[{"memory_key":"deploy_window","memory_type":"semantic","content_excerpt":"Deploys run Tue and Thu only.","similarity":0.9,"version":7}]
	}`, nil)

	allowSynthesis := false
	out, err := newClient(srv).Ask(context.Background(), "when can I deploy?", &AskOptions{AllowSynthesis: &allowSynthesis})
	if err != nil {
		t.Fatal(err)
	}
	assertBody(t, rec, map[string]any{
		"org": "acme", "namespace": "support", "agent": "assistant",
		"query": "when can I deploy?", "allow_synthesis": false,
	})
	if out.Answer != "" {
		t.Errorf("answer = %q, want none with allow_synthesis=false", out.Answer)
	}
	if len(out.Results) != 1 || out.Results[0].MemoryKey != "deploy_window" {
		t.Errorf("results = %+v", out.Results)
	}
}

func TestOutcomeRecordsTheKey(t *testing.T) {
	srv, rec := fakeServer(t, 200, `{"recorded":true,"evidence_count_after":4,"quarantined":false}`, nil)

	out, err := newClient(srv).Outcome(context.Background(), "deploy_window", OutcomeUsed)
	if err != nil {
		t.Fatal(err)
	}

	if rec.path != "/v1/memory.outcome" {
		t.Errorf("path = %s", rec.path)
	}
	assertBody(t, rec, map[string]any{
		"org": "acme", "namespace": "support", "agent": "assistant",
		"memory_key": "deploy_window", "outcome": "used",
	})
	if *out != (OutcomeResult{Recorded: true, EvidenceCountAfter: 4}) {
		t.Errorf("result = %+v", *out)
	}
}

func TestOutcomeAddressesByIDAndCarriesTheOptions(t *testing.T) {
	srv, rec := fakeServer(t, 200, `{"recorded":true,"evidence_count_after":2,"quarantined":true}`, nil)

	out, err := newClient(srv).Outcome(context.Background(), "", OutcomeNegative,
		&OutcomeOptions{MemoryID: "m-9", Weight: 3, Source: "review"})
	if err != nil {
		t.Fatal(err)
	}
	assertBody(t, rec, map[string]any{
		"org": "acme", "namespace": "support", "agent": "assistant",
		"memory_id": "m-9", "outcome": "negative", "weight": float64(3), "source": "review",
	})
	if !out.Quarantined {
		t.Errorf("quarantined = false, want true")
	}
}

func TestOutcomeWithoutOptionsSendsOnlyTheKeyAndOutcome(t *testing.T) {
	srv, rec := fakeServer(t, 200, `{"recorded":true,"evidence_count_after":1,"quarantined":false}`, nil)

	if _, err := New(Config{BaseURL: srv.URL, Org: "acme", Namespace: "support"}).Outcome(context.Background(), "freeze", OutcomePositive); err != nil {
		t.Fatal(err)
	}
	assertBody(t, rec, map[string]any{"org": "acme", "namespace": "support", "memory_key": "freeze", "outcome": "positive"})
}
