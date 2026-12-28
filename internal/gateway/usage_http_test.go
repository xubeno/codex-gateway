package gateway

import (
	"context"
	"math"
	"net/http"
	"strings"
	"testing"

	"codexgateway/internal/oauth"
	"github.com/tidwall/gjson"
)

// Request handlers and the encrypted store are real. The transport only
// returns synthetic JSON or SSE, and testGateway traps any unstubbed refresh.
func usageReply(usage string, stream bool) *http.Response {
	body := `{"id":"resp_usage","status":"completed","output":[{"type":"message","content":[{"text":"OK"}]}]`
	if usage != "" {
		body += `,"usage":` + usage
	}
	body += "}"
	if !stream {
		return mockResponse(200, "application/json", body)
	}
	end := "data: " + `{"type":"response.completed","response":` + body + "}\n\n"
	// A repeated terminal event must not add another sample or increment usage.
	return mockResponse(200, "text/event-stream", deltaFrame+end+end)
}

func checkHTTPUsage(t *testing.T, s *Store, want ...UsageRow) {
	t.Helper()
	// Compare timestamps and elapsed time to the HTTP log, avoiding sleeps.
	logs, _, err := s.recent()
	if err != nil {
		t.Fatal(err)
	}
	for i := range want {
		var seen int64
		for _, r := range logs {
			if r.KeyID == want[i].KeyID && r.Model == want[i].Model {
				want[i].Last = max(want[i].Last, r.Time)
				want[i].Millis += r.Millis
				seen++
			}
		}
		if seen != want[i].Requests || want[i].Last == "" {
			t.Fatalf("key ID %d, model %s: got %d logs, want %d", want[i].KeyID, want[i].Model, seen, want[i].Requests)
		}
		want[i].AverageMillis = usageNumber(math.Round(10*float64(want[i].Millis)/float64(seen)) / 10)
		if want[i].CacheInput > 0 {
			want[i].CacheRate = usageNumber(math.Round(1000*float64(want[i].Cached)/float64(want[i].CacheInput)) / 10)
		}
	}
	checkUsageRows(t, s, 0, want...)
}

func TestHTTPUsageByKeyModelAndProtocol(t *testing.T) {
	g, key := testGateway(t)
	first := storedKeys(t, g.store, 1)[0]
	// Identical labels must not merge distinct keys, even on the same model.
	secondID, err := g.store.AddKey(first.Name)
	if err != nil {
		t.Fatal(err)
	}
	second := storedKeySecret(t, g.store, secondID)
	replies := []*http.Response{
		usageReply(`{"input_tokens":120,"output_tokens":20,"total_tokens":140,"input_tokens_details":{"cached_tokens":90},"output_tokens_details":{"reasoning_tokens":7}}`, false),
		usageReply(`{"input_tokens":50,"output_tokens":12,"input_tokens_details":{"cached_tokens":0},"output_tokens_details":{"reasoning_tokens":0}}`, true),
		usageReply(`{"input_tokens":11,"output_tokens":3,"input_tokens_details":{"cached_tokens":5},"output_tokens_details":{"reasoning_tokens":2}}`, true),
		usageReply(`{"total_tokens":37}`, true),
		usageReply(`{"input_tokens":6,"output_tokens":2}`, true),
	}
	g.client.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != responsesURL || len(replies) == 0 {
			t.Fatal("unexpected upstream request")
		}
		res := replies[0]
		replies = replies[1:]
		return res, nil
	})

	w := gatewayRequest(t, g, "POST", "/v1/responses", key, requestBody, 200)
	if gjson.Get(w.Body.String(), "usage.input_tokens_details.cached_tokens").Int() != 90 {
		t.Fatal("Responses JSON lost cache detail")
	}
	w = gatewayRequest(t, g, "POST", "/v1/responses", key, `{"model":"test","input":"sample","stream":true}`, 200)
	if !w.Flushed || strings.Count(w.Body.String(), "event: response.completed") != 1 {
		t.Fatal("expected a single Responses SSE terminal event")
	}
	w = gatewayRequest(t, g, "POST", "/v1/chat/completions", second, chatBody, 200)
	if !w.Flushed || strings.Count(w.Body.String(), `"total_tokens":14`) != 1 ||
		!strings.Contains(w.Body.String(), `"cached_tokens":5`) || !strings.Contains(w.Body.String(), `"reasoning_tokens":2`) {
		t.Fatal("Chat stream lost or duplicated usage")
	}
	w = gatewayRequest(t, g, "POST", "/v1/chat/completions", key, `{"model":"other","messages":[{"role":"user","content":"sample"}]}`, 200)
	if gjson.Get(w.Body.String(), "usage.total_tokens").Int() != 37 {
		t.Fatal("non-streaming Chat lost a total-only usage report")
	}
	// A client that omits include_usage should still contribute to the same
	// local group as the Responses calls using this key and model.
	w = gatewayRequest(t, g, "POST", "/v1/chat/completions", key, `{"model":"test","stream":true,"messages":[{"role":"user","content":"sample"}]}`, 200)
	if !w.Flushed || strings.Contains(w.Body.String(), `"usage"`) || len(replies) != 0 {
		t.Fatal("Chat stream ignored the usage opt-in")
	}

	checkHTTPUsage(t, g.store,
		UsageRow{KeyID: first.ID, Key: first.Name, Model: "test", Requests: 3, Success: 3,
			Tokens: 210, Input: 176, Output: 34, Cached: 90, Reasoning: 7, CacheInput: 170,
			TokenSamples: 3, InputSamples: 3, OutputSamples: 3, CacheSamples: 2, ReasoningSamples: 2},
		UsageRow{KeyID: secondID, Key: first.Name, Model: "test", Requests: 1, Success: 1,
			Tokens: 14, Input: 11, Output: 3, Cached: 5, Reasoning: 2, CacheInput: 11,
			TokenSamples: 1, InputSamples: 1, OutputSamples: 1, CacheSamples: 1, ReasoningSamples: 1},
		UsageRow{KeyID: first.ID, Key: first.Name, Model: "other", Requests: 1, Success: 1, Tokens: 37, TokenSamples: 1})

	// For the two same-named keys the combined hit rate is 95 / 181,
	// not the average of their rates or the fraction of hit requests.
	report, err := g.store.Report(0)
	if err != nil || len(report.Keys) != 2 || report.Summary.Tokens != 261 ||
		report.Summary.CacheRate == nil || *report.Summary.CacheRate != 52.5 {
		t.Fatalf("incorrect summary for 5 calls across two keys: %v", err)
	}
	for _, group := range report.Keys {
		r := group.Summary
		if r.CacheRate == nil || r.AverageMillis == nil {
			t.Fatalf("missing measured rates for key ID %d", r.KeyID)
		}
		switch r.KeyID {
		case first.ID:
			if r.Tokens != 247 || *r.CacheRate != 52.9 || len(group.Models) != 2 {
				t.Fatal("primary key must include both models with a 90/170 cache ratio")
			}
		case secondID:
			if r.Tokens != 14 || *r.CacheRate != 45.5 || len(group.Models) != 1 {
				t.Fatal("secondary key must keep its own 5/11 cache ratio")
			}
		default:
			t.Fatal("unexpected key in usage report")
		}
	}
}

func TestHTTPUsageMissingAndInvalidDetails(t *testing.T) {
	g, key := testGateway(t)
	k := storedKeys(t, g.store, 1)[0]
	// Unknown counts, impossible cache hits and zero input are not cache misses.
	for _, raw := range []string{
		"",
		`{"input_tokens":20,"output_tokens":5}`,
		`{"input_tokens":5,"output_tokens":1,"input_tokens_details":{"cached_tokens":6},"output_tokens_details":{"reasoning_tokens":2}}`,
		`{"input_tokens":0,"output_tokens":2,"input_tokens_details":{"cached_tokens":0}}`,
		`{"input_tokens":8,"output_tokens":1,"input_tokens_details":{"cached_tokens":8}}`,
	} {
		g.client.Transport = mockTransport(func(*http.Request) (*http.Response, error) {
			return usageReply(raw, false), nil
		})
		gatewayRequest(t, g, "POST", "/v1/responses", key, requestBody, 200)
	}
	checkHTTPUsage(t, g.store, UsageRow{KeyID: k.ID, Key: k.Name, Model: "test", Requests: 5, Success: 5,
		Tokens: 42, Input: 33, Output: 9, Cached: 8, CacheInput: 8,
		TokenSamples: 4, InputSamples: 4, OutputSamples: 4, CacheSamples: 1})
}

func TestHTTPUsageInterruptedChat(t *testing.T) {
	g, key := testGateway(t)
	k := storedKeys(t, g.store, 1)[0]
	g.client.Transport = mockTransport(func(*http.Request) (*http.Response, error) {
		// Counts in intermediate frames are cumulative. The upstream disconnects
		// after two such frames, without a completed response.
		progress := "data: " + `{"type":"response.in_progress","response":{"usage":{"input_tokens":16,"input_tokens_details":{"cached_tokens":5}}}}` + "\n\n"
		tail := "data: " + `{"type":"response.output_text.delta","delta":"X","usage":{"output_tokens":3,"output_tokens_details":{"reasoning_tokens":1}}}` + "\n\n"
		return mockResponse(200, "text/event-stream", progress+progress+deltaFrame+tail), nil
	})
	w := gatewayRequest(t, g, "POST", "/v1/chat/completions", key, chatBody, 200)
	if !strings.Contains(w.Body.String(), "upstream_error") || strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatal("interrupted stream reported as successful")
	}
	checkHTTPUsage(t, g.store, UsageRow{KeyID: k.ID, Key: k.Name, Model: "test", Requests: 1, Success: 0,
		Tokens: 19, Input: 16, Output: 3, Cached: 5, Reasoning: 1, CacheInput: 16,
		TokenSamples: 1, InputSamples: 1, OutputSamples: 1, CacheSamples: 1, ReasoningSamples: 1})
}

func TestHTTPUsageRefreshIsOneRequest(t *testing.T) {
	for _, status := range []int{200, 502} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			g, key := testGateway(t)
			k := storedKeys(t, g.store, 1)[0]
			calls, refreshes := 0, 0
			g.refresh = func(_ context.Context, a oauth.Account) (oauth.Account, error) {
				refreshes++
				a.Access = "mock-after-refresh"
				return a, nil
			}
			g.client.Transport = mockTransport(func(*http.Request) (*http.Response, error) {
				calls++
				if calls == 1 || status == 502 {
					return mockResponse(401, "application/json", `{"error":"expired","usage":{"total_tokens":999}}`), nil
				}
				return usageReply(`{"input_tokens":14,"output_tokens":6,"input_tokens_details":{"cached_tokens":4},"output_tokens_details":{"reasoning_tokens":2}}`, true), nil
			})
			gatewayRequest(t, g, "POST", "/v1/responses", key, requestBody, status)
			if calls != 2 || refreshes != 1 {
				t.Fatalf("got %d attempts, %d refreshes", calls, refreshes)
			}
			want := UsageRow{KeyID: k.ID, Key: k.Name, Model: "test", Requests: 1}
			if status == 200 {
				want.Success = 1
				want.Tokens, want.Input, want.Output = 20, 14, 6
				want.Cached, want.Reasoning, want.CacheInput = 4, 2, 14
				want.TokenSamples, want.InputSamples, want.OutputSamples = 1, 1, 1
				want.CacheSamples, want.ReasoningSamples = 1, 1
			}
			checkHTTPUsage(t, g.store, want)
		})
	}
}
