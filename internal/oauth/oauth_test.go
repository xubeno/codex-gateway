package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Mock only the transport so tests also exercise redirect handling and form
// encoding. No request reaches the actual authorization service.
type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func respond(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func jwt(claims string) string {
	return "mock." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".mock"
}

func tokenBody() string {
	data, _ := json.Marshal(map[string]any{
		"access_token":  jwt(`{"https://api.openai.com/auth":{"chatgpt_account_id":"work","chatgpt_user_id":"me","chatgpt_plan_type":"plus"}}`),
		"id_token":      jwt(`{"email":"tester@example.org"}`),
		"refresh_token": "fake-refresh",
		"expires_in":    3600,
	})
	return string(data)
}

func callback(a *attempt, raw string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/auth/callback?"+raw, nil)
	r.Host = "localhost:1455"
	a.ServeHTTP(w, r)
	return w
}

func mustAttempt(t *testing.T, ctx context.Context, p provider) *attempt {
	t.Helper()
	a, err := newAttempt(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestLoginExchange(t *testing.T) {
	var challenge string
	p := provider{transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.String() != issuer+"/oauth/token" || r.ParseForm() != nil {
			t.Fatal("unexpected token request")
		}
		form := r.PostForm
		sum := sha256.Sum256([]byte(form.Get("code_verifier")))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != challenge ||
			form.Get("redirect_uri") != DefaultRedirectURI || form.Get("client_id") != ClientID ||
			form.Get("grant_type") != "authorization_code" || form.Get("code") != "mock+code" {
			t.Fatal("wrong PKCE exchange")
		}
		return respond(200, tokenBody()), nil
	})}
	a := mustAttempt(t, t.Context(), p)
	target, err := url.Parse(a.authorizeURL())
	if err != nil || target.Scheme != "https" || target.Host != "auth.openai.com" || target.Path != "/oauth/authorize" {
		t.Fatal("wrong authorization endpoint")
	}
	q := target.Query()
	challenge = q.Get("code_challenge")
	if len(a.verifier) != 128 || len(a.state) != 64 || len(challenge) != 43 || q.Get("code_challenge_method") != "S256" ||
		q.Get("redirect_uri") != DefaultRedirectURI || q.Get("state") == "" || q.Has("code_verifier") ||
		!strings.Contains(q.Get("scope"), "offline_access") {
		t.Fatal("invalid authorization query")
	}
	prefix := "state=" + q.Get("state")
	for _, raw := range []string{"state=wrong&code=x", prefix + "&code=a&code=b", prefix + "&code=x&iss=https://other.invalid", prefix + "&code=x&error=denied", prefix, prefix + "&code=%xx"} {
		if w := callback(a, raw); w.Code != 400 || a.consumed.Load() {
			t.Fatal("invalid callback consumed login")
		}
	}
	valid := prefix + "&code=mock%2Bcode&iss=" + url.QueryEscape(issuer)
	w := callback(a, valid)
	if w.Code != 200 || w.Header().Get("Referrer-Policy") != "no-referrer" ||
		w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "mock") {
		t.Fatal("wrong browser response")
	}
	out := <-a.result
	got := out.account
	if out.err != nil || got.AccountID != "work" || got.UserID != "me" ||
		got.Plan != "plus" || got.Label != "t***@example.org" || got.Refresh != "fake-refresh" ||
		time.Until(got.ExpiresAt) < 59*time.Minute {
		t.Fatal("wrong login outcome")
	}
	if callback(a, valid).Code != http.StatusGone {
		t.Fatal("accepted callback twice")
	}
}

func TestCallbackConsumedOnce(t *testing.T) {
	var calls atomic.Int32
	a := mustAttempt(t, t.Context(), provider{transportFunc(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return respond(200, tokenBody()), nil
	})})
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() { defer wg.Done(); callback(a, "state="+a.state+"&code=mock") }()
	}
	wg.Wait()
	if calls.Load() != 1 || len(a.result) != 1 {
		t.Fatal("parallel callbacks must exchange once")
	}
}

func TestCancelAndDenial(t *testing.T) {
	blocked := provider{transportFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("denied or cancelled login attempted token exchange")
		return nil, nil
	})}
	ctx, cancel := context.WithCancel(t.Context())
	a := mustAttempt(t, ctx, blocked)
	cancel()
	if _, err := Login(ctx, func(string) error { t.Fatal("cancelled login opened browser"); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal("missing login cancellation")
	}
	if callback(a, "state="+a.state+"&code=mock").Code != http.StatusGone {
		t.Fatal("expired callback accepted")
	}
	b := mustAttempt(t, t.Context(), blocked)
	w := callback(b, "state="+b.state+"&error=denied&error_description=private")
	if w.Code != 400 || strings.Contains(w.Body.String(), "private") || (<-b.result).err == nil {
		t.Fatal("authorization denial should be terminal and private")
	}
}

func TestRefreshAndAccountBoundary(t *testing.T) {
	old := Account{AccountID: "work", UserID: "me", Refresh: "old", Label: "t***@example.org"}
	data := tokenBody()
	p := provider{transportFunc(func(r *http.Request) (*http.Response, error) {
		if r.ParseForm() != nil || r.PostForm.Get("grant_type") != "refresh_token" || r.PostForm.Get("refresh_token") != "old" {
			t.Fatal("incorrect refresh form")
		}
		if r.PostForm.Get("scope") != "openid profile email" || r.PostForm.Get("client_id") != ClientID ||
			r.Header.Get("originator") != "" || r.UserAgent() != "" {
			t.Fatal("unexpected scope or custom client headers")
		}
		return respond(200, data), nil
	})}
	got, err := p.refresh(t.Context(), old)
	if err != nil || got.Refresh != "fake-refresh" || got.AccountID != old.AccountID {
		t.Fatal("rotation failed")
	}
	old.UserID = "different"
	if _, err := p.refresh(t.Context(), old); err == nil {
		t.Fatal("wrong user")
	}
	old.UserID, old.AccountID = "me", "other"
	if _, err := p.refresh(t.Context(), old); err == nil {
		t.Fatal("wrong account")
	}
	data = `{"access_token":"new","expires_in":"3600"}`
	got, err = p.refresh(t.Context(), old)
	if err != nil || got.Refresh != "old" || got.Label != old.Label {
		t.Fatal("missing optional fields discarded existing credentials")
	}
	data = `{"access_token":"new","expires_in":-1}`
	if _, err := p.refresh(t.Context(), old); err == nil {
		t.Fatal("accepted expired access token")
	}
}

func TestAccountFromTokenMetadata(t *testing.T) {
	token := &OAuthTokenResponse{
		AccessToken:  jwt(`{"aud":["work"],"exp":4102444800}`),
		IDToken:      jwt(`{"aud":"work","email":"member@example.org","https://api.openai.com/auth":{"chatgpt_account_id":"work","user_id":"member","chatgpt_plan_type":"plus"}}`),
		RefreshToken: "mock",
	}
	account, err := accountFromToken(token, Account{})
	if err != nil || account.ExpiresAt.Unix() != 4102444800 || account.UserID != "member" ||
		account.AccountID != "work" || account.Plan != "plus" || account.Label != "m***@example.org" {
		t.Fatal("account metadata unavailable")
	}
	token.IDToken = "invalid"
	if _, err := accountFromToken(token, Account{}); err == nil {
		t.Fatal("missing account accepted")
	}
}

func TestTokenRedirectAndErrorsArePrivate(t *testing.T) {
	for _, status := range []int{307, 400, 500, 200} {
		calls := 0
		p := provider{transportFunc(func(*http.Request) (*http.Response, error) {
			calls++
			r := respond(status, "remote-private")
			r.Header.Set("Location", "https://invalid.example/remote-private")
			return r, nil
		})}
		_, err := p.refresh(t.Context(), Account{AccountID: "work", Refresh: "local-private"})
		if err == nil || strings.Contains(err.Error(), "private") || calls != 1 {
			t.Fatal("redirect or private error exposed")
		}
	}
}

func TestLoopbackLifecycle(t *testing.T) {
	for _, mode := range []string{"login", "cancel", "open-error"} {
		t.Run(mode, func(t *testing.T) {
			l, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer l.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			a := mustAttempt(t, ctx, provider{transportFunc(func(*http.Request) (*http.Response, error) {
				return respond(200, tokenBody()), nil
			})})
			result, err := a.serve(func(target string) error {
				if mode == "cancel" {
					cancel()
					return nil
				}
				if mode == "open-error" {
					return errors.New("private")
				}
				u, err := url.Parse(target)
				if err != nil {
					t.Fatal("invalid authorization URL")
				}
				req, err := http.NewRequestWithContext(ctx, "GET", "http://"+l.Addr().String()+"/auth/callback?code=mock&state="+u.Query().Get("state"), nil)
				if err != nil {
					t.Fatal(err)
				}
				req.Host = "localhost:1455"
				client := http.Client{Transport: &http.Transport{}}
				res, err := client.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer res.Body.Close()
				body, err := io.ReadAll(res.Body)
				if res.StatusCode != 200 || err != nil || !strings.Contains(string(body), "授权成功") {
					t.Fatal("login page incomplete")
				}
				return nil
			}, []net.Listener{l})
			switch mode {
			case "login":
				if err != nil || result.AccountID != "work" {
					t.Fatal("loopback login failed")
				}
			case "cancel":
				if !errors.Is(err, context.Canceled) {
					t.Fatal("callback server ignored cancellation")
				}
			case "open-error":
				if err == nil || strings.Contains(err.Error(), "private") {
					t.Fatal("browser launch error should be private")
				}
			}
			if mode == "login" {
				conn, err := net.DialTimeout("tcp4", l.Addr().String(), time.Second)
				if err == nil {
					conn.Close()
					t.Fatal("callback server still running after successful login")
				}
			}
		})
	}
}
