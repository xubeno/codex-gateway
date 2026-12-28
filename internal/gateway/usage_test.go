package gateway

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func usageNumber(x float64) *float64 { return &x }

// Match by the three grouping dimensions without relying on the UI's sort order.
func checkUsageRows(t *testing.T, s *Store, days int, want ...UsageRow) {
	t.Helper()
	rows, err := s.Usage(days)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(want) {
		t.Fatalf("Usage(%d) returned %d groups, expected %d: %+v", days, len(rows), len(want), rows)
	}
	for _, expected := range want {
		found := false
		for _, got := range rows {
			if got.KeyID != expected.KeyID || got.Key != expected.Key || got.Model != expected.Model {
				continue
			}
			if !reflect.DeepEqual(got, expected) {
				t.Fatalf("Usage(%d) mismatch\n got %+v\nwant %+v", days, got, expected)
			}
			found = true
			break
		}
		if !found {
			t.Fatalf("Usage(%d) missing %+v in %+v", days, expected, rows)
		}
	}
}

// Build the original schema directly. The old log had only a name even when
// the database still contained a key with exactly that name.
func legacyUsageDB(t *testing.T, path string, at time.Time) int64 {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE keys (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, mask TEXT NOT NULL,
			digest BLOB UNIQUE NOT NULL, cipher BLOB NOT NULL, active BOOLEAN NOT NULL DEFAULT 1);
		CREATE TABLE logs (id INTEGER PRIMARY KEY, stamp TEXT NOT NULL, route TEXT, model TEXT,
			keyname TEXT, detail TEXT, status INTEGER, tokens INTEGER, millis INTEGER);
		CREATE TABLE daily (day TEXT PRIMARY KEY, requests INTEGER, success INTEGER, tokens INTEGER, unknown INTEGER, millis INTEGER);
	`)
	if err != nil {
		t.Fatal(err)
	}
	id, err := insertKey(db, "编辑器")
	if err != nil {
		t.Fatal(err)
	}
	// Fill the old ring buffer. The first live request must evict a detail row
	// without removing the associated usage from the historical group.
	_, err = db.Exec(`
		WITH RECURSIVE seq(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM seq WHERE n<500)
		INSERT INTO logs(stamp,route,model,keyname,detail,status,tokens,millis)
		SELECT ?, '/v1/responses','mock','编辑器','', CASE WHEN n=500 THEN 502 ELSE 200 END,
			CASE WHEN n=500 THEN -1 ELSE 10 END, 2 FROM seq`, at.Format(time.DateTime))
	if err != nil {
		t.Fatal(err)
	}
	// Existing global counters can exceed retained logs. They must not be
	// attributed to a guessed key or counted a second time on upgrade.
	if _, err = db.Exec("INSERT INTO daily VALUES (?,550,549,5490,1,1100)", at.Format(time.DateOnly)); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestUsageMigratesLegacyOnceWithoutAssigningSameName(t *testing.T) {
	path := filepath.Join(t.TempDir(), "upgrade.db")
	now := time.Now().Truncate(time.Second)
	id := legacyUsageDB(t, path, now)
	s := storeFixture(t, path)
	if key := storedKeys(t, s, 1)[0]; key.ID != id || key.Name != "编辑器" {
		t.Fatal("migration changed current key")
	}
	legacy := UsageRow{KeyID: 0, Key: "编辑器", Model: "mock", Last: now.Format(time.DateTime),
		Requests: 500, Success: 499, Tokens: 4990, TokenSamples: 499, Millis: 1000, AverageMillis: usageNumber(2)}
	checkUsageRows(t, s, 0, legacy)
	historical, _, err := s.recent()
	if err != nil || len(historical) == 0 {
		t.Fatalf("cannot read migrated details: %v", err)
	}
	if r := historical[0]; r.KeyID != 0 || r.Tokens != -1 || r.Input != -1 || r.Output != -1 || r.Cached != -1 || r.Reasoning != -1 {
		t.Fatal("migration replaced missing measurements with reported values")
	}
	if err := s.recordAt(Record{KeyID: id, Key: "编辑器", Model: "mock", Route: "/v1/responses",
		Status: 200, Tokens: 15, Input: 10, Output: 5, Cached: 8, Reasoning: 1, Millis: 7}, now); err != nil {
		t.Fatal(err)
	}
	current := UsageRow{KeyID: id, Key: "编辑器", Model: "mock", Last: now.Format(time.DateTime),
		Requests: 1, Success: 1, Millis: 7, Tokens: 15, Input: 10, Output: 5, Cached: 8, Reasoning: 1,
		CacheInput: 10, TokenSamples: 1, InputSamples: 1, OutputSamples: 1, CacheSamples: 1, ReasoningSamples: 1,
		CacheRate: usageNumber(80), AverageMillis: usageNumber(7)}
	var retained int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM logs").Scan(&retained); err != nil || retained != 500 {
		t.Fatalf("legacy retention boundary: %d rows, %v", retained, err)
	}
	checkUsageRows(t, s, 0, legacy, current)
	for i := 0; i < 3; i++ {
		if i == 1 {
			if err := s.ClearLogs(); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s = storeFixture(t, path)
		checkUsageRows(t, s, 0, legacy, current)
		report, err := s.Report(0)
		if err != nil || len(report.Keys) != 2 || report.Keys[0].State != "legacy" || report.Keys[0].Mask != "" ||
			report.Keys[1].State != "enabled" || report.Summary.Requests != 501 || report.Summary.Tokens != 5005 ||
			report.UnattributedRequests != 50 ||
			report.Summary.CacheRate == nil || *report.Summary.CacheRate != 80 {
			t.Fatalf("legacy group or report totals changed on restart %d: %v", i, err)
		}
		logs, stats, err := s.recent()
		if err != nil || (i >= 1 && len(logs) != 0) || stats != (Stats{Requests: 551, Success: 550, Tokens: 5505, Unknown: 1, Millis: 1107}) {
			t.Fatalf("global totals changed on restart %d: %+v, %v", i, stats, err)
		}
	}
}

func TestUsageGroupsByKeyGenerationAndModel(t *testing.T) {
	s := storeFixture(t, filepath.Join(t.TempDir(), "usage.db"))
	old := storedKeys(t, s, 1)[0]
	checkUsageRows(t, s, 0)
	at := time.Now().Truncate(time.Second)
	save := func(k Key, model string, count int64) UsageRow {
		t.Helper()
		if err := s.recordAt(Record{KeyID: k.ID, Key: k.Name, Model: model, Route: "/v1/chat/completions",
			Status: 200, Tokens: count, Input: -1, Output: -1, Reasoning: -1, Cached: -1}, at); err != nil {
			t.Fatal(err)
		}
		return UsageRow{KeyID: k.ID, Key: k.Name, Model: model, Last: at.Format(time.DateTime),
			Requests: 1, Success: 1, Tokens: count, TokenSamples: 1, AverageMillis: usageNumber(0)}
	}
	first := save(old, "model-a", 17)
	if err := s.ChangeKey(old.ID, "rotate"); err != nil {
		t.Fatal(err)
	}
	next := storedKeys(t, s, 1)[0]
	if old.ID == next.ID || old.Name != next.Name {
		t.Fatal("rotation did not produce a new key of the same name")
	}
	second := save(next, "model-a", 3)
	third := save(next, "model-b", 5)
	if _, err := s.AddKey("从未使用"); err != nil {
		t.Fatal(err)
	}
	checkUsageRows(t, s, 0, first, second, third)
	report, err := s.Report(0)
	if err != nil || len(report.Keys) != 3 || report.Keys[0].State != "archived" || report.Keys[0].Mask != "" ||
		report.Keys[1].State != "enabled" || len(report.Keys[1].Models) != 2 || report.Keys[1].Mask != next.Mask ||
		report.Keys[2].Summary.Requests != 0 || report.Keys[2].Summary.CacheRate != nil || report.Keys[2].Summary.AverageMillis != nil {
		t.Fatalf("archived, active, and unused keys were not distinct: %v", err)
	}
}

func TestUsageDateWindows(t *testing.T) {
	s := storeFixture(t, filepath.Join(t.TempDir(), "usage.db"))
	key := storedKeys(t, s, 1)[0]
	now := time.Now().Truncate(time.Second)
	// Out-of-order timestamps exercise MAX(stamp), not insertion order.
	for _, age := range []int{0, 1, 6, 7, 29, 30, 90} {
		err := s.recordAt(Record{KeyID: key.ID, Key: key.Name, Model: "mock", Route: "/v1/responses", Status: 200,
			Tokens: 10, Input: 8, Output: 2, Cached: 5, Reasoning: 1, Millis: 3}, now.AddDate(0, 0, -age))
		if err != nil {
			t.Fatal(err)
		}
	}
	for days, n := range map[int]int64{1: 1, 7: 3, 30: 5, 0: 7} {
		checkUsageRows(t, s, days, UsageRow{KeyID: key.ID, Key: key.Name, Model: "mock", Last: now.Format(time.DateTime),
			Requests: n, Success: n, Tokens: 10 * n, Input: 8 * n, Output: 2 * n, Cached: 5 * n, Reasoning: n, Millis: 3 * n,
			CacheInput: 8 * n, TokenSamples: n, InputSamples: n, OutputSamples: n, CacheSamples: n, ReasoningSamples: n,
			CacheRate: usageNumber(62.5), AverageMillis: usageNumber(3)})
	}
	if _, err := s.Usage(-1); err == nil {
		t.Fatal("negative day count accepted")
	}
}

func TestUsageCacheOnlyCountsReportedValidPairs(t *testing.T) {
	s := storeFixture(t, filepath.Join(t.TempDir(), "usage.db"))
	key := storedKeys(t, s, 1)[0]
	now := time.Now().Truncate(time.Second)
	// Missing totals and zero tokens are distinct. Cache hits have a separate
	// denominator from the total amount of known input and all requests.
	events := []Record{
		{Status: 200, Tokens: 110, Input: 100, Output: 10, Cached: 80, Reasoning: 2},
		{Status: 200, Tokens: -1, Input: 400, Output: -1, Cached: 0, Reasoning: -1},
		{Status: 200, Tokens: 20, Input: 20, Output: 0, Cached: 20, Reasoning: 0},
		{Status: 200, Tokens: 40, Input: 32, Output: 8, Cached: -1, Reasoning: 3},
		{Status: 200, Tokens: 0, Input: 0, Output: 0, Cached: 0, Reasoning: 0},
		{Status: 200, Tokens: -1, Input: 10, Output: -1, Cached: 11, Reasoning: -1},
		{Status: 200, Tokens: -1, Input: -1, Output: 4, Cached: 1, Reasoning: -1},
		{Status: 502, Tokens: -1, Input: -1, Output: -1, Cached: -1, Reasoning: -1},
	}
	for i, r := range events {
		r.KeyID, r.Key, r.Model, r.Route = key.ID, key.Name, "mock", "/v1/responses"
		if err := s.recordAt(r, now.AddDate(0, 0, -(i%2))); err != nil {
			t.Fatal(err)
		}
	}
	// Across both days the token-weighted cache hit ratio is 100/520.
	checkUsageRows(t, s, 7, UsageRow{KeyID: key.ID, Key: key.Name, Model: "mock", Last: now.Format(time.DateTime),
		Requests: 8, Success: 7, Tokens: 170, Input: 562, Output: 22, Cached: 100, Reasoning: 5,
		CacheInput: 520, TokenSamples: 4, InputSamples: 6, OutputSamples: 5, CacheSamples: 3, ReasoningSamples: 4,
		CacheRate: usageNumber(19.2), AverageMillis: usageNumber(0)})
}

func TestUsageRollsBackWithLogAndDailyTotals(t *testing.T) {
	s := storeFixture(t, filepath.Join(t.TempDir(), "usage.db"))
	key := storedKeys(t, s, 1)[0]
	if _, err := s.db.Exec("CREATE TEMP TRIGGER fail_daily_insert BEFORE INSERT ON daily BEGIN SELECT RAISE(ABORT,'simulated failure'); END;"); err != nil {
		t.Fatal(err)
	}
	if err := s.record(Record{KeyID: key.ID, Key: key.Name, Model: "mock", Route: "/v1/responses", Status: 200,
		Tokens: 100, Input: 90, Output: 10, Cached: 5, Reasoning: 1}); err == nil {
		t.Fatal("failed write was ignored")
	}
	checkUsageRows(t, s, 0)
	if logs, stats, err := s.recent(); err != nil || len(logs) != 0 || stats != (Stats{}) {
		t.Fatalf("failed write left log or daily data: %+v, %v", stats, err)
	}
}

func TestUsageReportWeightsByInputAndRequestCounts(t *testing.T) {
	s := storeFixture(t, filepath.Join(t.TempDir(), "usage.db"))
	first := storedKeys(t, s, 1)[0]
	id, err := s.AddKey("other")
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []Record{
		{KeyID: first.ID, Key: first.Name, Model: "a", Input: 60, Cached: 50, Millis: 50},
		{KeyID: first.ID, Key: first.Name, Model: "b", Input: 30, Cached: 0, Millis: 100},
		{KeyID: first.ID, Key: first.Name, Model: "b", Input: 20, Cached: 10, Millis: 125},
		{KeyID: id, Key: "other", Model: "a", Input: 390, Cached: 25, Millis: 505},
	} {
		r.Status, r.Tokens, r.Route = 200, r.Input, "/v1/responses"
		if err := s.record(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.ChangeKey(first.ID, "disable"); err != nil {
		t.Fatal(err)
	}
	report, err := s.Report(0)
	if err != nil || len(report.Keys) != 2 {
		t.Fatalf("missing groups: %v", err)
	}
	if r := report.Summary; r.Requests != 4 || r.CacheSamples != 4 || r.CacheInput != 500 || r.Cached != 85 ||
		r.CacheRate == nil || *r.CacheRate != 17 || r.AverageMillis == nil || *r.AverageMillis != 195 {
		t.Fatalf("combined rates should be 85/500 and 780/4: %+v", r)
	}
	key := report.Keys[1]
	if r := key.Summary; key.State != "disabled" || len(key.Models) != 2 || r.KeyID != first.ID ||
		r.CacheRate == nil || *r.CacheRate != 54.5 || r.AverageMillis == nil || *r.AverageMillis != 91.7 {
		t.Fatalf("by-key rates should be 60/110 and 275/3: %+v", r)
	}
}
