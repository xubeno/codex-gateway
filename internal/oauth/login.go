package oauth

import (
	"context"
	"crypto/subtle"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

type outcome struct {
	account Account
	err     error
}

// A login attempt is scoped to one callback server and one verifier. An
// unrelated localhost request cannot consume the pending authorization.
type attempt struct {
	ctx             context.Context
	provider        provider
	state, verifier string
	consumed        atomic.Bool
	result          chan outcome
}

func newAttempt(ctx context.Context, p provider) (*attempt, error) {
	state, err := GenerateState()
	if err != nil {
		return nil, errors.New("创建登录会话失败")
	}
	verifier, err := HexVerifier()
	if err != nil {
		return nil, errors.New("创建授权校验码失败")
	}
	return &attempt{ctx: ctx, provider: p, state: state, verifier: verifier, result: make(chan outcome, 1)}, nil
}

func (a *attempt) authorizeURL() string {
	return BuildAuthorizationURLForPlatform(a.state, Challenge(a.verifier), DefaultRedirectURI, "openai")
}

// Login opens the system browser only after reserving the callback port.
func Login(ctx context.Context, open func(string) error) (Account, error) {
	if ctx.Err() != nil {
		return Account{}, ctx.Err()
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	a, err := newAttempt(ctx, provider{})
	if err != nil {
		return Account{}, err
	}
	portError := errors.New("无法监听本机 1455 端口，请关闭其他登录流程后重试")
	v4, err := net.Listen("tcp4", "127.0.0.1:1455")
	if err != nil {
		return Account{}, portError
	}
	defer v4.Close()
	listeners := []net.Listener{v4}
	// Browsers may resolve localhost to either address. If ::1 exists, also
	// reserve that address before launching the browser, or fail closed.
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return Account{}, portError
	}
	for _, addr := range addrs {
		ip, ok := addr.(*net.IPNet)
		if ok && ip.IP.Equal(net.IPv6loopback) {
			v6, err := net.Listen("tcp6", "[::1]:1455")
			if err != nil {
				return Account{}, portError
			}
			defer v6.Close()
			listeners = append(listeners, v6)
			break
		}
	}
	return a.serve(open, listeners)
}

func (a *attempt) serve(open func(string) error, listeners []net.Listener) (Account, error) {
	srv := &http.Server{
		Handler: a, ErrorLog: log.New(io.Discard, "", 0),
		MaxHeaderBytes: 32 << 10, ReadTimeout: 5 * time.Second,
		WriteTimeout: 40 * time.Second, IdleTimeout: 5 * time.Second,
	}
	srv.SetKeepAlivesEnabled(false)
	defer func() {
		limit, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		if srv.Shutdown(limit) != nil {
			srv.Close()
		}
	}()
	failed := make(chan struct{}, len(listeners))
	for _, l := range listeners {
		go func() {
			if err := srv.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
				failed <- struct{}{}
			}
		}()
	}
	if err := open(a.authorizeURL()); err != nil {
		return Account{}, errors.New("未能打开系统浏览器，请检查默认浏览器后重试")
	}
	select {
	case <-a.ctx.Done():
		if errors.Is(a.ctx.Err(), context.DeadlineExceeded) {
			return Account{}, errors.New("登录已超时，请重新发起授权")
		}
		return Account{}, a.ctx.Err()
	case <-failed:
		return Account{}, errors.New("本机登录回调服务已中断，请重试")
	case r := <-a.result:
		return r.account, r.err
	}
}

func (a *attempt) validCallback(r *http.Request) (url.Values, bool) {
	if r.Method != http.MethodGet || !strings.EqualFold(r.Host, "localhost:1455") ||
		r.URL.EscapedPath() != "/auth/callback" || r.URL.IsAbs() || len(r.URL.RawQuery) > 16384 {
		return nil, false
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(a.state)) != 1 ||
		q.Has("iss") && q.Get("iss") != issuer ||
		q.Has("code") == q.Has("error") || q.Get("code") == "" && q.Get("error") == "" {
		return nil, false
	}
	for _, values := range q {
		if len(values) != 1 {
			return nil, false
		}
	}
	return q, true
}

func (a *attempt) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'; base-uri 'none'")
	page := func(status int, message string) {
		w.WriteHeader(status)
		io.WriteString(w, `<!doctype html><html lang="zh-CN"><meta charset="utf-8"><title>Codex Gateway</title><h2>Codex Gateway</h2><p>`+message+`</p></html>`)
	}
	q, valid := a.validCallback(r)
	if !valid {
		page(http.StatusBadRequest, "回调地址与本次登录不匹配，请返回原授权页面。")
		return
	}
	if a.ctx.Err() != nil || !a.consumed.CompareAndSwap(false, true) {
		page(http.StatusGone, "本次回调已处理或已过期，请返回应用。")
		return
	}
	var out outcome
	if q.Get("error") != "" {
		out.err = errors.New("本次登录未获授权")
	} else {
		token, err := a.provider.ExchangeCode(a.ctx, q.Get("code"), a.verifier)
		if err != nil {
			out.err = err
		} else {
			out.account, out.err = accountFromToken(token, Account{})
		}
	}
	if out.err != nil {
		page(http.StatusBadRequest, "授权未完成，请返回应用重新登录。")
	} else {
		page(http.StatusOK, "授权成功，可以关闭本页并返回应用。")
	}
	a.result <- out
}
