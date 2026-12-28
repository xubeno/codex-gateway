package gateway

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"codexgateway/internal/oauth"
)

func storeFixture(t *testing.T, path string) *Store {
	t.Helper()
	s, err := OpenStore(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func fakeStoredAccount() oauth.Account {
	return oauth.Account{
		Access: "mock-fictitious-access-never-plaintext", Refresh: "mock-fictitious-refresh-never-plaintext",
		AccountID: "mock-account-id-example", UserID: "mock-user-id-example",
		Label: "m***@example.invalid", Plan: "test-plan",
		ExpiresAt: time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

func storedKeys(t *testing.T, s *Store, want int) []Key {
	t.Helper()
	keys, err := s.Keys()
	if err != nil || len(keys) != want {
		t.Fatalf("key list length %d, want %d: %v", len(keys), want, err)
	}
	return keys
}

func storedKeySecret(t *testing.T, s *Store, id int64) string {
	t.Helper()
	v, err := s.Secret(id)
	if err != nil || len(v) != 73 || !strings.HasPrefix(v, "sk-codex-") {
		t.Fatalf("missing key %d: %v", id, err)
	}
	if k, ok := s.authenticate(v); !ok || k.ID != id {
		t.Fatalf("new key %d failed authentication", id)
	}
	return v
}

func checkRetired(t *testing.T, s *Store, id int64, secret string) {
	t.Helper()
	if got, err := s.Secret(id); err == nil || got != "" {
		t.Fatalf("retired key %d is still readable", id)
	}
	if _, ok := s.authenticate(secret); ok {
		t.Fatalf("retired key %d is still valid", id)
	}
}

// Check the entire test directory after SQLite closes, including any journal
// or WAL files. Never include a secret or the file contents in test output.
func assertNoStoredPlaintext(t *testing.T, dir string, secrets ...string) {
	t.Helper()
	files, err := os.ReadDir(dir)
	if err != nil || len(files) == 0 {
		t.Fatalf("could not inspect database files: %v", err)
	}
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range secrets {
			if bytes.Contains(b, []byte(secret)) {
				t.Fatalf("plaintext credential found in %s", f.Name())
			}
		}
	}
}

func TestStoreEncryptedRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "gateway.db")
	s := storeFixture(t, path)
	a, port, err := s.config()
	if err != nil || a != (oauth.Account{}) || port != 8788 {
		t.Fatalf("unexpected fresh configuration: %v", err)
	}
	key := storedKeys(t, s, 1)[0]
	secret := storedKeySecret(t, s, key.ID)
	if !key.Enabled || key.Mask == secret || !strings.HasSuffix(key.Mask, secret[len(secret)-6:]) {
		t.Fatal("default key must be active and masked")
	}
	want := fakeStoredAccount()
	if err := s.saveAccount(want); err != nil {
		t.Fatal(err)
	}
	if err := s.setPort(18238); err != nil {
		t.Fatal(err)
	}
	var cipher, digest []byte
	if err := s.db.QueryRow("SELECT cipher, digest FROM keys WHERE id=?", key.ID).Scan(&cipher, &digest); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(secret))
	if !bytes.Equal(digest, hash[:]) || bytes.Contains(cipher, []byte(secret)) {
		t.Fatal("expected digest and protected copy")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	assertNoStoredPlaintext(t, dir, secret, want.Access, want.Refresh, want.AccountID, want.UserID, want.Label)

	s = storeFixture(t, path)
	got, port, err := s.config()
	if err != nil || port != 18238 || got != want {
		t.Fatalf("account or port not restored after restart: %v", err)
	}
	if storedKeys(t, s, 1)[0] != key || storedKeySecret(t, s, key.ID) != secret {
		t.Fatal("restart changed the default key")
	}
	// A malformed encrypted value must fail closed and never return the raw bytes.
	if _, err := s.db.Exec("UPDATE config SET account=x'010203'; UPDATE keys SET cipher=x'010203'"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.config(); err == nil {
		t.Fatal("accepted damaged account ciphertext")
	}
	if v, err := s.Secret(key.ID); err == nil || v != "" {
		t.Fatal("damaged key ciphertext returned data")
	}
}

func TestStoreKeyLifecycle(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	s := storeFixture(t, path)
	base := storedKeys(t, s, 1)[0]
	first := storedKeySecret(t, s, base.ID)
	for _, invalid := range []string{"", first[:72], first + "z", "sk-codex-" + strings.Repeat("x", 64), base.Mask} {
		if _, ok := s.authenticate(invalid); ok {
			t.Fatal("invalid local key admitted")
		}
	}
	for _, invalid := range []string{" ", "bad\nname", "bad\tname", strings.Repeat("名", 29)} {
		if _, err := s.AddKey(invalid); err == nil {
			t.Fatal("invalid name accepted")
		}
	}
	id, err := s.AddKey("  编辑器  ")
	if err != nil {
		t.Fatal(err)
	}
	second := storedKeySecret(t, s, id)
	if key := storedKeys(t, s, 2)[1]; key.Name != "编辑器" || key.ID != id || first == second {
		t.Fatal("added key identity invalid")
	}
	if err := s.ChangeKey(id, "disable"); err != nil {
		t.Fatal(err)
	}
	checkRetired(t, s, id, second)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = storeFixture(t, path)
	if storedKeys(t, s, 2)[1].Enabled {
		t.Fatal("restart reactivated a disabled key")
	}
	checkRetired(t, s, id, second)
	if err := s.ChangeKey(id, "enable"); err != nil {
		t.Fatal(err)
	}
	if storedKeySecret(t, s, id) != second {
		t.Fatal("re-enabling changed the credential")
	}
	if err := s.ChangeKey(id, "rotate"); err != nil {
		t.Fatal(err)
	}
	checkRetired(t, s, id, second)
	next := storedKeys(t, s, 2)[1]
	if next.ID == id || next.Name != "编辑器" {
		t.Fatal("rotation did not preserve the key name with a fresh ID")
	}
	third := storedKeySecret(t, s, next.ID)
	if err := s.ChangeKey(next.ID, "delete"); err != nil {
		t.Fatal(err)
	}
	checkRetired(t, s, next.ID, third)
	if err := s.ChangeKey(base.ID, "delete"); err == nil {
		t.Fatal("last key deleted")
	}
	if err := s.ChangeKey(base.ID, "invalid"); err == nil {
		t.Fatal("unknown operation accepted")
	}
	if storedKeys(t, s, 1)[0] != base || storedKeySecret(t, s, base.ID) != first {
		t.Fatal("unrelated key changed")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	assertNoStoredPlaintext(t, filepath.Dir(path), first, second, third)
}

func TestStoreUnlinkAtomicReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	s := storeFixture(t, path)
	account := fakeStoredAccount()
	if err := s.saveAccount(account); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddKey("工具"); err != nil {
		t.Fatal(err)
	}
	keys := storedKeys(t, s, 2)
	old := []string{storedKeySecret(t, s, keys[0].ID), storedKeySecret(t, s, keys[1].ID)}
	if err := s.ChangeKey(keys[1].ID, "disable"); err != nil {
		t.Fatal(err)
	}
	// Simulate a write failure at the end of unlink's transaction. Neither the
	// account nor the original key set may be partially deleted.
	if _, err := s.db.Exec("CREATE TEMP TRIGGER reject_insert BEFORE INSERT ON keys BEGIN SELECT RAISE(ABORT,'simulated failure'); END;"); err != nil {
		t.Fatal(err)
	}
	if err := s.unlink(); err == nil {
		t.Fatal("unlink ignored a failed replacement")
	}
	if got, _, err := s.config(); err != nil || got != account {
		t.Fatalf("unlink failure lost the account: %v", err)
	}
	if storedKeys(t, s, 2)[1].Enabled || storedKeySecret(t, s, keys[0].ID) != old[0] {
		t.Fatal("unlink failure changed keys")
	}
	if _, err := s.db.Exec("DROP TRIGGER reject_insert"); err != nil {
		t.Fatal(err)
	}
	if err := s.unlink(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = storeFixture(t, path)
	if got, _, err := s.config(); err != nil || got != (oauth.Account{}) {
		t.Fatalf("unlink did not clear credentials: %v", err)
	}
	if err := s.saveAccount(oauth.Account{AccountID: "next", Access: "mock-new-access"}); err != nil {
		t.Fatal(err)
	}
	for i, k := range keys {
		checkRetired(t, s, k.ID, old[i])
	}
	replacement := storedKeys(t, s, 1)[0]
	storedKeySecret(t, s, replacement.ID)
}

func TestStoreUsageAndLogs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "gateway.db")
	s := storeFixture(t, path)
	if logs, stats, err := s.recent(); err != nil || len(logs) != 0 || stats != (Stats{}) {
		t.Fatalf("unexpected initial activity: %v", err)
	}
	for _, r := range []Record{
		{Route: "/v1/responses", Model: "mock", Key: "A", Status: 200, Tokens: 14, Millis: 150},
		{Route: "/v1/chat/completions", Model: "mock", Key: "B", Status: 429, Tokens: 0, Millis: 30, Detail: "限流"},
		{Route: "/v1/responses", Model: "mock", Key: "A", Status: 200, Tokens: -1, Millis: 210},
	} {
		if err := s.record(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = storeFixture(t, path)
	logs, stats, err := s.recent()
	want := Stats{Requests: 3, Success: 2, Tokens: 14, Unknown: 1, Millis: 390}
	if err != nil || stats != want || len(logs) != 3 {
		t.Fatalf("incorrect activity: %+v, logs %d: %v", stats, len(logs), err)
	}
	if logs[0].Tokens != -1 || logs[1].Detail != "限流" || logs[1].Key != "B" || logs[2].Tokens != 14 {
		t.Fatal("recent entries lost data or order")
	}
	if err := s.ClearLogs(); err != nil {
		t.Fatal(err)
	}
	if logs, stats, err := s.recent(); err != nil || len(logs) != 0 || stats != want {
		t.Fatalf("clearing details altered daily totals: %v", err)
	}
}

func TestStoreUsageRetention(t *testing.T) {
	s := storeFixture(t, filepath.Join(t.TempDir(), "gateway.db"))
	// Seed historical records with a single statement to avoid 500 disk commits.
	_, err := s.db.Exec(`
		WITH RECURSIVE past(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM past WHERE i<500)
		INSERT INTO logs(stamp,route,model,keyname,detail,status,tokens,millis)
		SELECT '2000-01-01 00:00:00','/v1/responses','mock','A','',200,i,1 FROM past;
		INSERT INTO daily VALUES ('2000-01-01',500,500,125250,0,500);`)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.record(Record{Status: 200, Tokens: 501, Millis: 4}); err != nil {
		t.Fatal(err)
	}
	logs, stats, err := s.recent()
	if err != nil || len(logs) != 100 || logs[0].Tokens != 501 || logs[99].Tokens != 402 || stats.Requests != 1 {
		t.Fatalf("latest 100 rows or daily boundary incorrect: %v", err)
	}
	var entries, expired int
	if err := s.db.QueryRow("SELECT count(*), (SELECT count(*) FROM daily WHERE day='2000-01-01') FROM logs").Scan(&entries, &expired); err != nil {
		t.Fatal(err)
	}
	if entries != 500 || expired != 0 {
		t.Fatalf("expected 500 stored events and no expired totals, got %d and %d", entries, expired)
	}
}
