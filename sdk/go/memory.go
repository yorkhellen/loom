package loom

import (
	"context"
	"encoding/json"
	"fmt"
)

// SetOptions are optional fields of memory.set.
type SetOptions struct {
	// MemoryType classifies the fact; blank lets the server use "semantic".
	MemoryType string
	Tags       []string
}

// SetResult is what memory.set answers.
type SetResult struct {
	MemoryID string `json:"memory_id"`
	// Version is the nanosecond version the server assigned to the row.
	Version int64 `json:"version"`
	// ContentSHA256 is the SHA-256 of the value just written.
	ContentSHA256 string `json:"content_sha256"`
	// Status is the row's lifecycle status (active, duplicate, proposed);
	// blank on a write that stored no row.
	Status string `json:"status"`
	// Noop is true when the call wrote nothing because the store already held the fact.
	Noop bool `json:"noop"`
}

// Set saves value under key: plain text, or anything that encodes to a JSON object,
// list or scalar. Writing a key that already holds a row adds a new version.
func (c *Client) Set(ctx context.Context, key string, value any, opts *SetOptions) (*SetResult, error) {
	in := struct {
		identity
		MemoryKey  string   `json:"memory_key"`
		Value      any      `json:"value"`
		MemoryType string   `json:"memory_type,omitempty"`
		Tags       []string `json:"tags,omitempty"`
	}{identity: c.identity, MemoryKey: key, Value: value}
	if opts != nil {
		in.MemoryType, in.Tags = opts.MemoryType, opts.Tags
	}
	var out SetResult
	if err := c.call(ctx, "memory.set", in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Memory is what memory.get answers.
type Memory struct {
	// Found is false when no live row holds the key; the other fields are then empty.
	Found    bool   `json:"found"`
	MemoryID string `json:"memory_id"`
	// Value is the stored value as JSON; decode it with json.Unmarshal.
	Value      json.RawMessage `json:"value"`
	MemoryType string          `json:"memory_type"`
	Version    int64           `json:"version"`
	Tags       []string        `json:"tags"`
}

// Get reads the live row of key: under the client's agent first, then the
// same user's row under any agent. A missing key is not an error: Found is false.
func (c *Client) Get(ctx context.Context, key string) (*Memory, error) {
	in := struct {
		identity
		MemoryKey string `json:"memory_key"`
	}{identity: c.identity, MemoryKey: key}
	var out Memory
	if err := c.call(ctx, "memory.get", in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SearchOptions are optional fields of memory.search.
type SearchOptions struct {
	// TopK caps the hits returned; zero lets the server use 5.
	TopK int
	// MemoryType restricts the search to one type; blank searches every searchable type.
	MemoryType string
	// Tags keeps only rows carrying any of these tags.
	Tags []string
}

// SearchHit is one ranked memory.
type SearchHit struct {
	MemoryKey      string  `json:"memory_key"`
	MemoryType     string  `json:"memory_type"`
	ContentExcerpt string  `json:"content_excerpt"`
	Distance       float64 `json:"distance"`
	Similarity     float64 `json:"similarity"`
	Version        int64   `json:"version"`
	// Origin says where a decision came from: meeting, chat, document or recorded; empty
	// on any other row.
	Origin string `json:"origin,omitempty"`
	// Confirmation says whether a person stands behind a decision at its current content;
	// a meeting or chat decision whose State is unconfirmed is a lead to check. Nil on any
	// other row.
	Confirmation *Confirmation `json:"confirmation,omitempty"`
	// CheckFlags are a meeting decision's words to check against the recording.
	CheckFlags []CheckFlagOut `json:"check_flags,omitempty"`
}

// SearchResult is what memory.search answers.
type SearchResult struct {
	// Results are the ranked hits, best first; empty when nothing passed the noise floor.
	Results []SearchHit `json:"results"`
	// Degraded names each fallback the answer was served from, as "provider: effect (kind)"; nil when there was none.
	Degraded []string `json:"degraded"`
}

// Search ranks the memories that answer query. With no agent bound, it reads every
// agent's rows in the namespace; with one, only that agent's.
func (c *Client) Search(ctx context.Context, query string, opts *SearchOptions) (*SearchResult, error) {
	in := struct {
		identity
		Query      string   `json:"query"`
		TopK       int      `json:"top_k,omitempty"`
		MemoryType string   `json:"memory_type,omitempty"`
		Tags       []string `json:"tags,omitempty"`
	}{identity: c.identity, Query: query}
	if opts != nil {
		in.TopK, in.MemoryType, in.Tags = opts.TopK, opts.MemoryType, opts.Tags
	}
	var out SearchResult
	if err := c.call(ctx, "memory.search", in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteResult is what memory.delete answers.
type DeleteResult struct {
	// Found is false when no live row of the key exists in the namespace.
	Found bool `json:"found"`
	// Tombstoned is true when a live row was found and a tombstone written over it.
	Tombstoned bool  `json:"tombstoned"`
	Version    int64 `json:"version"`
}

// Delete tombstones the live row of key, tried under the client's agent first,
// then the same user's row under any agent.
func (c *Client) Delete(ctx context.Context, key string) (*DeleteResult, error) {
	in := struct {
		identity
		MemoryKey string `json:"memory_key"`
	}{identity: c.identity, MemoryKey: key}
	var out DeleteResult
	if err := c.call(ctx, "memory.delete", in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Outcome is the outcome Client.Outcome records.
type Outcome string

// Outcome values for Client.Outcome.
const (
	// OutcomePositive adds evidence to the row.
	OutcomePositive Outcome = "positive"
	// OutcomeNegative records harm and counts toward the auto-quarantine threshold.
	OutcomeNegative Outcome = "negative"
	// OutcomeUsed adds search-side reinforcement.
	OutcomeUsed Outcome = "used"
)

// AskSource is how memory.ask served the answer; see the AskSource values.
type AskSource string

// AskSource values for AskResult.Source.
const (
	// AskSourceSynthesized is an answer the synthesizer wrote from the cited keys.
	AskSourceSynthesized AskSource = "synthesized"
	// AskSourceRetrievalOnly carries the recalled memories and no answer, because
	// AllowSynthesis was false or synthesis was skipped. MemoryKeys then holds
	// every recalled key rather than citations.
	AskSourceRetrievalOnly AskSource = "retrieval_only"
	// AskSourceAbstained is an ask the memories did not answer.
	AskSourceAbstained AskSource = "abstained"
	// AskSourceRecord is an answer from an exact record, not from synthesis.
	AskSourceRecord AskSource = "record"
	// AskSourcePrecedent is the earlier answer to this question, served because
	// its evidence is byte-identical.
	AskSourcePrecedent AskSource = "precedent"
)

// AskOptions are optional fields of memory.ask.
type AskOptions struct {
	// TopK caps the candidates recalled for synthesis; zero lets the server use 15.
	TopK int
	// MemoryType restricts the read to one type, as Search's does: blank asks over
	// facts (reflections excluded), "reflection" over past runs' process lessons.
	MemoryType string
	// Tags keeps only rows carrying any of these tags.
	Tags []string
	// MaxAnswerChars caps the answer length; zero leaves the server's default (unbounded).
	MaxAnswerChars int
	// AllowSynthesis, when false, returns the recalled memories without an answer.
	AllowSynthesis *bool
}

// AskResult is what memory.ask answers.
type AskResult struct {
	// Answer is the answer; blank when the server abstained or ran retrieval_only.
	Answer string `json:"answer"`
	// Source says how the answer was served: one of the AskSource values. It is
	// AskSourceRetrievalOnly on an ask that returned memories only, where Abstain
	// is false and Answer is blank.
	Source AskSource `json:"source"`
	// Abstain is true when the server answered nothing because the memories did not say.
	Abstain bool `json:"abstain"`
	// AbstainReason says why the server abstained, or why synthesis was skipped, when it was.
	AbstainReason string `json:"abstain_reason"`
	// MemoryKeys are the memories the answer drew on; every recalled key on a
	// retrieval_only answer.
	MemoryKeys []string `json:"memory_keys"`
	// Results are the ranked memories recalled for synthesis, best first.
	Results []SearchHit `json:"results"`
	// Degraded names each fallback the answer was served from; nil when there was none.
	Degraded []string `json:"degraded"`
}

// Ask answers query with a synthesis grounded in the caller's memories: the
// answer, the keys it drew on, and the ranked recall that fed it. The server
// abstains (Abstain true, Answer blank) when the memories do not say. With
// AllowSynthesis false it returns the memories alone: Source is
// AskSourceRetrievalOnly, Answer is blank and Abstain is false, so read Source
// before treating MemoryKeys as citations.
func (c *Client) Ask(ctx context.Context, query string, opts *AskOptions) (*AskResult, error) {
	in := struct {
		identity
		Query          string   `json:"query"`
		TopK           int      `json:"top_k,omitempty"`
		MemoryType     string   `json:"memory_type,omitempty"`
		Tags           []string `json:"tags,omitempty"`
		MaxAnswerChars int      `json:"max_answer_chars,omitempty"`
		AllowSynthesis *bool    `json:"allow_synthesis,omitempty"`
	}{identity: c.identity, Query: query}
	if opts != nil {
		in.TopK, in.MemoryType, in.Tags, in.MaxAnswerChars, in.AllowSynthesis =
			opts.TopK, opts.MemoryType, opts.Tags, opts.MaxAnswerChars, opts.AllowSynthesis
	}
	var out AskResult
	if err := c.call(ctx, "memory.ask", in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// OutcomeOptions are optional fields of memory.outcome.
type OutcomeOptions struct {
	// MemoryID addresses the row by stable id; blank addresses it by Key, and the
	// server resolves MemoryID first when both are set.
	MemoryID string
	// Weight is how many events the outcome counts as; zero uses 1.
	Weight int
	// Source is a caller-supplied tag naming where the outcome came from, kept on
	// the row's ledger; blank records none.
	Source string
}

// OutcomeResult is what memory.outcome answers.
type OutcomeResult struct {
	// Recorded is false when no live row of the key was found to record against,
	// or the usage write failed.
	Recorded bool `json:"recorded"`
	// EvidenceCountAfter is the row's evidence count after the outcome applied.
	EvidenceCountAfter int64 `json:"evidence_count_after"`
	// Quarantined is true when the outcome quarantined the row.
	Quarantined bool `json:"quarantined"`
}

// Outcome records what the caller did with a memory the answer cited, by key or
// by MemoryID: OutcomePositive adds evidence, OutcomeNegative records harm,
// OutcomeUsed adds search-side reinforcement. Key must not be blank unless
// opts carries a MemoryID. The call is stamped with the client's agent, as the
// other writes are, so it resolves a key to that agent's row.
func (c *Client) Outcome(ctx context.Context, key string, outcome Outcome, opts *OutcomeOptions) (*OutcomeResult, error) {
	const op = "memory.outcome"
	in := struct {
		identity
		MemoryKey string `json:"memory_key,omitempty"`
		MemoryID  string `json:"memory_id,omitempty"`
		Outcome   string `json:"outcome"`
		Weight    int    `json:"weight,omitempty"`
		Source    string `json:"source,omitempty"`
	}{identity: c.identity, MemoryKey: key, Outcome: string(outcome)}
	if opts != nil {
		in.MemoryID, in.Weight, in.Source = opts.MemoryID, opts.Weight, opts.Source
	}
	// Neither address would send a body the server answers without recording
	// anything, so refuse it here.
	if in.MemoryKey == "" && in.MemoryID == "" {
		return nil, fmt.Errorf("%s: memory key or OutcomeOptions.MemoryID must be set", op)
	}
	var out OutcomeResult
	if err := c.call(ctx, op, in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
