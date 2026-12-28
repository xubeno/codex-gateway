package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"codexgateway/internal/oauth"
	"github.com/tidwall/gjson"
)

// Exercise the full handler, including the temporary encrypted SQLite store.
// Stub both ways out of the process: the transport and the refresh function.
type mockTransport func(*http.Request) (*http.Response, error)

func (f mockTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	return f(r)
}

func testGateway(t *testing.T) (*Gateway, string) {
	t.Helper()
	store := storeFixture(t, filepath.Join(t.TempDir(), "http.db"))
	a := fakeStoredAccount()
	a.ExpiresAt = time.Now().UTC().Add(time.Hour)
	if err := store.saveAccount(a); err != nil {
		t.Fatal(err)
	}
	g, err := New(store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(g.Close)
	g.client.Transport = mockTransport(func(*http.Request) (*http.Response, error) {
		t.Error("unexpected upstream request")
		return nil, errors.New("no network in tests")
	})
	g.refresh = func(context.Context, oauth.Account) (oauth.Account, error) {
		t.Error("unexpected refresh")
		return oauth.Account{}, errors.New("no refresh in tests")
	}
	return g, storedKeySecret(t, store, storedKeys(t, store, 1)[0].ID)
}

func mockResponse(status int, contentType, data string) *http.Response {
	h := http.Header{}
	h.Set("Content-Type", contentType)
	h.Set("Set-Cookie", "session=private-marker")
	return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(data))}
}

func gatewayRequest(t *testing.T, g *Gateway, method, path, key, data string, want int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(data))
	if key != "" {
		r.Header.Set("Authorization", "Bearer "+key)
	}
	// Clients cannot overwrite the account or pass session headers upstream.
	r.Header.Set("ChatGPT-Account-ID", "private-marker")
	r.Header.Set("Session_Id", "private-marker")
	r.Header.Set("Cookie", "session=private-marker")
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s: got HTTP %d; want %d", method, r.URL.Path, w.Code, want)
	}
	account := fakeStoredAccount()
	for _, secret := range []string{key, account.AccountID, account.Access, account.Refresh, "private-marker"} {
		if secret != "" && strings.Contains(w.Body.String(), secret) {
			t.Fatal("response exposed credentials or upstream diagnostics")
		}
	}
	if w.Header().Get("Set-Cookie") != "" || w.Header().Get("Location") != "" {
		t.Fatal("upstream headers leaked into response")
	}
	return w
}

func TestHTTPAdmissionAndDisconnect(t *testing.T) {
	g, key := testGateway(t)
	gatewayRequest(t, g, "GET", "/health", "", "", 200)
	gatewayRequest(t, g, "GET", "/v1/models", "", "", 401)
	gatewayRequest(t, g, "GET", "/v1/models", key+"x", "", 401)
	for _, query := range []string{"?api_key=", "?key="} {
		gatewayRequest(t, g, "GET", "/v1/models"+query+"unused", key, "", 400)
	}
	gatewayRequest(t, g, "POST", "/v1/models", key, "", 405)
	gatewayRequest(t, g, "POST", "/v1/unknown", key, "", 404)
	gatewayRequest(t, g, "POST", "/v1/responses", key, `{"input":"no model"}`, 400)
	if err := g.store.ChangeKey(storedKeys(t, g.store, 1)[0].ID, "disable"); err != nil {
		t.Fatal(err)
	}
	gatewayRequest(t, g, "GET", "/v1/models", key, "", 401)
	if err := g.Disconnect(); err != nil {
		t.Fatal(err)
	}
	gatewayRequest(t, g, "GET", "/v1/models", key, "", 401)
	fresh := storedKeySecret(t, g.store, storedKeys(t, g.store, 1)[0].ID)
	gatewayRequest(t, g, "GET", "/v1/models", fresh, "", 503)
}

func TestHTTPModelsAndQuota(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	g, key := testGateway(t)
	calls := 0
	g.client.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer "+g.account.Access ||
			r.Header.Get("ChatGPT-Account-ID") != g.account.AccountID || r.Header.Get("Cookie") != "" {
			t.Fatal("invalid metadata request")
		}
		switch r.URL.String() {
		case modelsURL + "?client_version=" + catalogFloor:
			return mockResponse(200, "application/json", `{"models":[{"slug":"test"},{"slug":"test"},{"slug":"other","visibility":"hide"}],"data":[{"id":"next"}]}`), nil
		case usageURL:
			return mockResponse(200, "application/json", `{"rate_limit":{
			    "primary_window":{"used_percent":10,"limit_window_seconds":604800,"reset_after_seconds":900},
			    "secondary_window":{"used_percent":35,"limit_window_seconds":18000,"reset_after_seconds":300}}}`), nil
		default:
			t.Fatal("unrecognized metadata upstream")
			return nil, nil
		}
	})
	for range 2 {
		w := gatewayRequest(t, g, "GET", "/v1/models", key, "", 200)
		reply := gjson.Parse(w.Body.String())
		if reply.Get("object").String() != "list" || reply.Get("data.#").Int() != 2 ||
			reply.Get("data.0.id").String() != "next" || reply.Get("data.1.id").String() != "test" {
			t.Fatal("invalid, duplicate or hidden model in the published list")
		}
	}
	if calls != 1 {
		t.Fatal("model catalog was not cached")
	}
	if err := g.Check(); err != nil {
		t.Fatal(err)
	}
	v, err := g.Status()
	if err != nil || calls != 3 || v.Today.Requests != 0 || v.Quota.Long.Remaining == nil ||
		*v.Quota.Long.Remaining != 90 || v.Quota.Short.Remaining == nil || *v.Quota.Short.Remaining != 65 {
		t.Fatal("quota windows were swapped or metadata queries were billed")
	}
}

const requestBody = `{"model":"test","input":"sample prompt","prompt_cache_key":"shared-cache"}`
const chatBody = `{"model":"test","messages":[{"role":"user","content":"sample prompt"}],"prompt_cache_key":"shared-cache","stream":true,"stream_options":{"include_usage":true}}`
const deltaFrame = "data: " + `{"type":"response.output_text.delta","delta":"OK"}` + "\n\n"
const finalFrame = "data: " + `{"type":"response.completed","response":{"id":"resp_1","output":[{"type":"message","content":[{"text":"OK"}]}],"usage":{"input_tokens":3,"output_tokens":4}}}` + "\n\n"

func TestHTTPInferenceAndKeyIsolation(t *testing.T) {
	g, key := testGateway(t)
	id, err := g.store.AddKey("secondary")
	if err != nil {
		t.Fatal(err)
	}
	second := storedKeySecret(t, g.store, id)
	var sessions []string
	g.client.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.String() != "https://chatgpt.com/backend-api/codex/responses" ||
			r.Header.Get("Authorization") != "Bearer "+g.account.Access || r.Header.Get("ChatGPT-Account-ID") != g.account.AccountID ||
			r.Header.Get("Accept") != "text/event-stream" || r.Header.Get("Cookie") != "" {
			t.Fatal("invalid upstream target, authentication or forwarded header")
		}
		body, err := io.ReadAll(r.Body)
		payload := gjson.ParseBytes(body)
		if err != nil || payload.Get("input.0.content").String() != "sample prompt" || payload.Get("store").Type != gjson.False ||
			payload.Get("stream").Type != gjson.True || payload.Get("messages").Exists() {
			t.Fatal("expected a normalized, non-persistent Responses request")
		}
		session := r.Header.Get("session_id")
		if session == "" || session == "shared-cache" || session == "private-marker" ||
			r.Header.Get("conversation_id") != session || payload.Get("prompt_cache_key").String() != session {
			t.Fatal("cache and session identifiers were not isolated")
		}
		sessions = append(sessions, session)
		v := mockResponse(200, "text/event-stream", deltaFrame+finalFrame+finalFrame)
		v.Header.Set("x-codex-primary-used-percent", "12.5")
		v.Header.Set("x-codex-primary-window-minutes", "300")
		return v, nil
	})
	w := gatewayRequest(t, g, "POST", "/v1/responses", key, requestBody, 200)
	if gjson.Get(w.Body.String(), "output.0.content.0.text").String() != "OK" {
		t.Fatal("non-streaming Responses did not aggregate")
	}
	for _, k := range []string{key, second} {
		w = gatewayRequest(t, g, "POST", "/v1/chat/completions", k, chatBody, 200)
		if !w.Flushed || strings.Count(w.Body.String(), `"content":"OK"`) != 1 ||
			!strings.Contains(w.Body.String(), `"total_tokens":7`) || strings.Count(w.Body.String(), "[DONE]") != 1 {
			t.Fatal("invalid Chat stream or repeated terminal")
		}
	}
	if len(sessions) != 3 || sessions[0] != sessions[1] || sessions[0] == sessions[2] {
		t.Fatal("cache identity was unstable or shared across local keys")
	}
	v, err := g.Status()
	if err != nil || v.Active != 0 || v.Today.Requests != 3 || v.Today.Success != 3 || v.Today.Tokens != 21 ||
		len(v.Records) != 3 || v.Records[0].Key != "secondary" || v.Quota.Short.Remaining == nil || *v.Quota.Short.Remaining != 87.5 {
		t.Fatal("usage, key attribution or header quota incorrect")
	}
	encoded, _ := json.Marshal(v)
	for _, text := range []string{key, second, g.account.Access, g.account.Refresh, "sample prompt", "shared-cache"} {
		if strings.Contains(string(encoded), text) {
			t.Fatal("private input or credentials in dashboard")
		}
	}
}

func TestHTTPRefreshAndRetryBound(t *testing.T) {
	for _, repeated := range []bool{false, true} {
		g, key := testGateway(t)
		initial := g.account
		next := initial
		next.Access, next.Refresh = "new-mock-access", "new-mock-refresh"
		calls, rotations := 0, 0
		g.refresh = func(_ context.Context, old oauth.Account) (oauth.Account, error) {
			rotations++
			if old != initial {
				t.Fatal("refresh used the wrong credentials")
			}
			return next, nil
		}
		g.client.Transport = mockTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 || repeated {
				return mockResponse(401, "application/json", `{"error":"private-marker"}`), nil
			}
			if r.Header.Get("Authorization") != "Bearer "+next.Access {
				t.Fatal("retry used stale credentials")
			}
			return mockResponse(200, "text/event-stream", finalFrame), nil
		})
		want := 200
		if repeated {
			want = 502
		}
		gatewayRequest(t, g, "POST", "/v1/responses", key, requestBody, want)
		saved, _, err := g.store.config()
		if err != nil || calls != 2 || rotations != 1 || saved != next {
			t.Fatal("401 should rotate once, persist and retry once")
		}
		records, stats, err := g.store.recent()
		if err != nil || len(records) != 1 || records[0].Status != want || stats.Requests != 1 {
			t.Fatal("retry recorded as a second client request")
		}
	}
}

func TestHTTPFailurePrivacy(t *testing.T) {
	g, key := testGateway(t)
	for _, tc := range []struct {
		code, want int
		retry      string
		body       string
	}{
		{429, 429, "42", "private-marker"},
		{429, 429, "", `{"error":{"type":"usage_limit_reached","resets_in_seconds":60,"message":"private-marker"}}`},
		{403, 403, "", "private-marker"},
		{302, 502, "", "private-marker"},
		{500, 500, "", "private-marker"},
		{0, 502, "", "private-marker"},
	} {
		calls := 0
		g.client.Transport = mockTransport(func(*http.Request) (*http.Response, error) {
			calls++
			if tc.code == 0 {
				return nil, errors.New(tc.body)
			}
			v := mockResponse(tc.code, "application/json", tc.body)
			v.Header.Set("Retry-After", tc.retry)
			v.Header.Set("Location", "https://other.invalid/private-marker")
			return v, nil
		})
		w := gatewayRequest(t, g, "POST", "/v1/responses", key, requestBody, tc.want)
		if calls != 1 || !gjson.Get(w.Body.String(), "error.code").Exists() {
			t.Fatal("unexpected retry, redirect or error envelope")
		}
		retry := w.Header().Get("Retry-After")
		if tc.code == 429 && (retry == "" || tc.retry != "" && retry != tc.retry) {
			t.Fatal("missing or incorrect Retry-After")
		}
	}
	g.client.Transport = mockTransport(func(*http.Request) (*http.Response, error) {
		return mockResponse(200, "text/event-stream", deltaFrame+"data: "+`{"type":"response.failed","response":{"error":"private-marker"}}`+"\n\n"), nil
	})
	w := gatewayRequest(t, g, "POST", "/v1/chat/completions", key, chatBody, 200)
	if !strings.Contains(w.Body.String(), "upstream_error") || strings.Contains(w.Body.String(), "[DONE]") {
		t.Fatal("partial output was reported as a completed response")
	}
	v, err := g.Status()
	records, _ := json.Marshal(v.Records)
	if err != nil || len(v.Records) != 7 || v.Records[0].Status != 502 || v.Today.Success != 0 ||
		v.Today.Tokens != 0 || strings.Contains(string(records), "private-marker") {
		t.Fatal("private error in dashboard or inaccurate failure accounting")
	}
}
