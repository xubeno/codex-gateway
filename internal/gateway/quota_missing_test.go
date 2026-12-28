package gateway

import (
	"math"
	"net/http"
	"testing"

	wire "codexgateway/internal/tokenrouter/protocol/openai"
)

func TestQuotaAbsentPercentIsNotZero(t *testing.T) {
	g, _ := testGateway(t)
	var jsonBody string
	g.client.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != usageURL {
			t.Fatal("unexpected upstream request")
		}
		return mockResponse(200, "application/json", jsonBody), nil
	})
	// The shorter window remains unknown when only its metadata was reported.
	for _, tc := range []struct{ name, field string }{
		{"missing", ""},
		{"null", `"used_percent":null,`},
		{"negative", `"used_percent":-0.1,`},
		{"out-of-range", `"used_percent":100.1,`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jsonBody = `{"rate_limit":{"primary_window":{` + tc.field + `"limit_window_seconds":18000,"reset_after_seconds":90},
				"secondary_window":{"used_percent":32.5,"limit_window_seconds":604800}}}`
			if err := g.fetchQuota(t.Context(), g.epoch); err != nil {
				t.Fatal(err)
			}
			q := g.quota
			if q.Short.Remaining != nil || q.Short.Minutes != 300 || q.Short.Reset <= 0 ||
				q.Long.Remaining == nil || *q.Long.Remaining != 67.5 || q.Long.Minutes != 10080 {
				t.Fatal("missing quota appeared as a measurement or displaced its valid peer")
			}
		})
	}
	jsonBody = `{"rate_limit":{"primary_window":{"used_percent":0,"limit_window_seconds":604800},
		"secondary_window":{"used_percent":100,"limit_window_seconds":18000}}}`
	if err := g.fetchQuota(t.Context(), g.epoch); err != nil {
		t.Fatal(err)
	}
	q := g.quota
	if q.Long.Remaining == nil || *q.Long.Remaining != 100 || q.Short.Remaining == nil || *q.Short.Remaining != 0 {
		t.Fatal("explicit zero or 100% was discarded")
	}
	for _, jsonBody = range []string{
		`{}`,
		`{"rate_limit":{"primary_window":{},"secondary_window":{"used_percent":null}}}`,
		`{"rate_limit":{"primary_window":{"used_percent":101},"secondary_window":{"used_percent":-1}}}`,
	} {
		if err := g.fetchQuota(t.Context(), g.epoch); err == nil {
			t.Fatal("empty quota query reported success")
		}
		if g.quota != q {
			t.Fatal("empty quota query replaced the last valid observation")
		}
	}
}

func TestQuotaHeaderRangeAndAccountBoundary(t *testing.T) {
	g := &Gateway{epoch: 2}
	for _, used := range []float64{math.Inf(1), math.Inf(-1), math.NaN(), -1, 101} {
		g.observe(2, &wire.OpenAICodexUsageSnapshot{PrimaryUsedPercent: &used})
		if g.quota.Updated != 0 {
			t.Fatal("invalid header replaced quota")
		}
	}
	used := 0.0
	g.observe(1, &wire.OpenAICodexUsageSnapshot{PrimaryUsedPercent: &used})
	if g.quota.Updated != 0 {
		t.Fatal("stale account affected quota")
	}
}
