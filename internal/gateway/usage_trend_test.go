package gateway

import (
	"path/filepath"
	"testing"
	"time"
)

// Values in expected are indexed by local calendar days before today.
// Unspecified dates are gaps and must not disappear from a populated series.
func checkUsageTrend(t *testing.T, today time.Time, days int, points []APIKeyUsageTrendPoint, summary UsageRow, expected map[int]APIKeyUsageTrendPoint) {
	t.Helper()
	if len(points) == 0 && len(expected) == 0 && summary.Requests == 0 && summary.Tokens == 0 && summary.TokenSamples == 0 {
		return
	}
	if len(points) != days {
		t.Fatalf("key %d: got %d daily points, want %d", summary.KeyID, len(points), days)
	}
	var requests, tokens, samples int64
	for i, point := range points {
		age := days - i - 1
		want := expected[age]
		want.Date = today.AddDate(0, 0, -age).Format(time.DateOnly)
		if point != want {
			t.Fatalf("key %d, day %d: got %+v, want %+v", summary.KeyID, i, point, want)
		}
		requests += point.Requests
		tokens += point.Tokens
		samples += point.TokenSamples
	}
	if requests != summary.Requests || tokens != summary.Tokens || samples != summary.TokenSamples {
		t.Fatalf("daily sums (%d requests, %d tokens, %d samples) disagree with %+v", requests, tokens, samples, summary)
	}
}

func TestUsageTrendByKeyAndLocalDay(t *testing.T) {
	s := storeFixture(t, filepath.Join(t.TempDir(), "trend.db"))
	first := storedKeys(t, s, 1)[0]
	// Same display name and overlapping models must not merge two key IDs.
	second, err := s.AddKey(first.Name)
	if err != nil {
		t.Fatal(err)
	}
	unused, err := s.AddKey("unused")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	for _, days := range []int{7, 30} {
		empty, err := s.Report(days)
		if err != nil {
			t.Fatal(err)
		}
		checkUsageTrend(t, today, days, empty.Trend, empty.Summary, nil)
	}
	record := func(id int64, model string, at time.Time, tokens int64) {
		t.Helper()
		r := Record{KeyID: id, Key: first.Name, Model: model, Route: "responses",
			Status: 200, Tokens: tokens, Input: -1, Output: -1, Cached: -1, Reasoning: -1}
		if err := s.recordAt(r, at.UTC()); err != nil {
			t.Fatal(err)
		}
	}
	// Write out of order, including both sides of the two midnight cutoffs.
	record(first.ID, "a", today, 10)
	record(second, "a", today, 2)
	record(first.ID, "b", today, 15)
	record(first.ID, "a", today, 2)
	record(first.ID, "a", today.AddDate(0, 0, -1), -1)
	record(second, "b", today.AddDate(0, 0, -2), 0)
	weekStart := today.AddDate(0, 0, -6)
	monthStart := today.AddDate(0, 0, -29)
	record(second, "a", weekStart.Add(-time.Second), 70)
	record(first.ID, "a", weekStart, 7)
	record(first.ID, "a", monthStart.Add(-time.Second), 300)
	record(second, "a", monthStart, 30)
	record(first.ID, "a", today.AddDate(0, 0, 1), 999)

	byKey := map[int64]map[int]APIKeyUsageTrendPoint{
		first.ID: {
			0: {Requests: 3, Tokens: 27, TokenSamples: 3},
			1: {Requests: 1, Tokens: 0, TokenSamples: 0}, // No upstream measurement.
			6: {Requests: 1, Tokens: 7, TokenSamples: 1},
		},
		second: {
			0:  {Requests: 1, Tokens: 2, TokenSamples: 1},
			2:  {Requests: 1, Tokens: 0, TokenSamples: 1}, // Explicitly measured zero.
			7:  {Requests: 1, Tokens: 70, TokenSamples: 1},
			29: {Requests: 1, Tokens: 30, TokenSamples: 1},
		},
		unused: nil,
	}
	combined := map[int]APIKeyUsageTrendPoint{}
	for _, series := range byKey {
		for age, p := range series {
			total := combined[age]
			total.Requests += p.Requests
			total.Tokens += p.Tokens
			total.TokenSamples += p.TokenSamples
			combined[age] = total
		}
	}
	verify := func() {
		t.Helper()
		for _, days := range []int{7, 30} {
			report, err := s.Report(days)
			if err != nil || len(report.Keys) != len(byKey) {
				t.Fatalf("Report(%d) returned %d keys: %v", days, len(report.Keys), err)
			}
			checkUsageTrend(t, today, days, report.Trend, report.Summary, combined)
			seen := map[int64]bool{}
			for _, key := range report.Keys {
				id := key.Summary.KeyID
				series, ok := byKey[id]
				if !ok || seen[id] {
					t.Fatalf("unexpected or duplicate key %d", id)
				}
				seen[id] = true
				checkUsageTrend(t, today, days, key.Trend, key.Summary, series)
			}
		}
	}
	verify()
	if err := s.ClearLogs(); err != nil {
		t.Fatal(err)
	}
	verify()

	for days, tokens := range map[int]int64{1: 29, 0: 436} {
		report, err := s.Report(days)
		if err != nil || report.Summary.Tokens != tokens || len(report.Trend) != 0 {
			t.Fatalf("Report(%d) expected %d tokens and no trend, got %d tokens and %d points: %v",
				days, tokens, report.Summary.Tokens, len(report.Trend), err)
		}
		for _, key := range report.Keys {
			if len(key.Trend) != 0 {
				t.Fatalf("Report(%d) unexpectedly returned a trend for key %d", days, key.Summary.KeyID)
			}
		}
	}
}
