package gateway

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeCatalogCache(t *testing.T, home, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestCatalogVersion(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	if got := catalogVersion(); got != catalogFloor {
		t.Fatalf("missing cache: got %q, want %q", got, catalogFloor)
	}
	for _, tc := range []struct{ cache, want string }{
		{`{"client_version":"0.9.999"}`, catalogFloor},
		{`{"client_version":"0.179.99"}`, catalogFloor},
		{`{"client_version":"0.180.1"}`, "0.180.1"},
		{`{"client_version":"0.201.10"}`, "0.201.10"},
		{`{"client_version":"1.0.0"}`, "1.0.0"},
		{`{"client_version":"0.200.0-beta.1"}`, catalogFloor},
		{`{"client_version":"0.200.1.1"}`, catalogFloor},
		{`{"client_version":"0.200.01"}`, catalogFloor},
		{`{"client_version":"0.4294967296.0"}`, catalogFloor},
		{`{"client_version":"0.200"}`, catalogFloor},
		{`{"client_version":"0.200.x"}`, catalogFloor},
		{`{"client_version":"0.200.0&target=other"}`, catalogFloor},
		{`{"client_version":123}`, catalogFloor},
		{`{"models":[{"client_version":"0.200.0"}]}`, catalogFloor},
		{`{"client_version":"0.200.0"`, catalogFloor},
	} {
		writeCatalogCache(t, home, tc.cache)
		if got := catalogVersion(); got != tc.want {
			t.Errorf("cache %s: got %q, want %q", tc.cache, got, tc.want)
		}
	}
}

func TestCatalogAccountModelsAndRefresh(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", home)
	g, key := testGateway(t)
	const endpoint = "https://chatgpt.com/backend-api/codex/models"
	version := catalogFloor
	unavailable := false
	modelCalls, quotaCalls := 0, 0
	g.client.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+g.account.Access ||
			r.Header.Get("ChatGPT-Account-ID") != g.account.AccountID || r.Header.Get("Accept") != "application/json" ||
			!strings.HasPrefix(r.UserAgent(), "codex-gateway/") || r.Header.Get("Originator") != "codex-gateway" {
			t.Fatal("metadata must use the gateway identity and the connected OAuth account")
		}
		switch r.URL.String() {
		case usageURL:
			quotaCalls++
			return mockResponse(200, "application/json", `{"rate_limit":{"primary_window":{"used_percent":15,"limit_window_seconds":18000}}}`), nil
		case endpoint + "?client_version=" + version:
			modelCalls++
			if !slices.Equal(r.Header.Values("Version"), []string{version}) {
				t.Fatal("Version must match the manifest client_version")
			}
			if unavailable {
				return mockResponse(503, "application/json", `{}`), nil
			}
			if version == catalogFloor {
				return mockResponse(200, "application/json", `{"models":[{"slug":"gpt-5.6-luna"}]}`), nil
			}
			return mockResponse(200, "application/json", `{"models":[{"slug":"new-b","visibility":"list"},{"slug":"new-a"},
				{"slug":"new-b"},{"slug":"secret-a","visibility":"hide"},{"slug":"secret-b","visibility":"hidden"}]}`), nil
		default:
			t.Fatal("unexpected upstream target or query string")
			return nil, nil
		}
	})
	assertCatalog := func(want ...string) {
		t.Helper()
		w := gatewayRequest(t, g, "GET", "/v1/models?client_version=9.9.9&target=other", key, "", 200)
		var result struct{ Data []struct{ ID string } }
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, item := range result.Data {
			got = append(got, item.ID)
		}
		status, err := g.Status()
		if err != nil || status.ModelsUpdated <= 0 || status.ModelRefreshFailed ||
			!slices.Equal(got, want) || !slices.Equal(status.Models, want) {
			t.Fatalf("HTTP %v, status %v, want %v (error %v)", got, status.Models, want, err)
		}
	}
	writeCatalogCache(t, home, `{"client_version":"0.146.0","models":[{"slug":"local-only"}]}`)
	assertCatalog("gpt-5.6-luna")
	if modelCalls != 1 || quotaCalls != 0 {
		t.Fatal("GET /v1/models should query only the manifest")
	}
	version = "0.201.10"
	writeCatalogCache(t, home, `{"client_version":"0.201.10","models":[{"slug":"local-only"}]}`)
	if err := g.Check(); err != nil {
		t.Fatal(err)
	}
	if modelCalls != 2 || quotaCalls != 1 {
		t.Fatal("Check must refresh the account catalog even while the first result is cached")
	}
	assertCatalog("new-a", "new-b")
	if modelCalls != 2 || quotaCalls != 1 {
		t.Fatal("subsequent API requests should reuse the refreshed account catalog")
	}
	unavailable = true
	if err := g.Check(); err == nil {
		t.Fatal("failed refresh was not reported")
	}
	status, err := g.Status()
	if err != nil || !status.ModelRefreshFailed || !slices.Equal(status.Models, []string{"new-a", "new-b"}) {
		t.Fatal("failed refresh must mark the last successful catalog as stale")
	}
	unavailable = false
	assertCatalog("new-a", "new-b")
	if modelCalls != 4 {
		t.Fatal("a stale catalog should be retried immediately without waiting for the cache TTL")
	}
}
