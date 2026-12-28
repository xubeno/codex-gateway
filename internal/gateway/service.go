package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"codexgateway/internal/oauth"
)

type Gateway struct {
	store                    *Store
	life                     context.Context
	cancel                   context.CancelFunc
	client                   *http.Client
	refresh                  func(context.Context, oauth.Account) (oauth.Account, error)
	refreshMu, catalogMu, mu sync.Mutex
	server                   *http.Server
	port                     int
	problem                  string
	slots                    chan struct{}
	inFlight                 int
	drained                  chan struct{}
	account                  oauth.Account
	epoch                    uint64
	loginCancel              context.CancelFunc
	models                   []string
	modelTime                time.Time
	modelRefreshFailed       bool
	quota                    Quota
}
type Status struct {
	Running, Connected, Connecting bool
	URL, Problem, Label, Plan      string
	Port, Active                   int
	Models                         []string
	ModelsUpdated                  int64
	ModelRefreshFailed             bool
	Quota                          Quota
	Keys                           []Key
	Records                        []Record
	Today                          Stats
}

func New(store *Store) (*Gateway, error) {
	a, port, err := store.config()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Gateway{store: store, life: ctx, cancel: cancel, client: client, refresh: oauth.Refresh,
		account: a, port: port, slots: make(chan struct{}, 4)}, nil
}
func (g *Gateway) Status() (Status, error) {
	g.mu.Lock()
	v := Status{Running: g.server != nil, Port: g.port, Problem: g.problem, URL: fmt.Sprintf("http://127.0.0.1:%d/v1", g.port),
		Active: len(g.slots), Connected: g.account.Access != "", Connecting: g.loginCancel != nil, Plan: g.account.Plan, Label: g.account.Label,
		Models: g.models, Quota: g.quota}
	if !g.modelTime.IsZero() {
		v.ModelsUpdated = g.modelTime.Unix()
	}
	v.ModelRefreshFailed = g.modelRefreshFailed
	g.mu.Unlock()
	var err error
	v.Keys, err = g.store.Keys()
	if err == nil {
		v.Records, v.Today, err = g.store.recent()
	}
	return v, err
}
func (g *Gateway) Login(open func(string) error) error {
	g.mu.Lock()
	if g.loginCancel != nil {
		g.mu.Unlock()
		return errors.New("已有授权正在进行")
	}
	ctx, stop := context.WithCancel(g.life)
	g.loginCancel = stop
	g.mu.Unlock()
	a, err := oauth.Login(ctx, open)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.loginCancel = nil
	defer stop()
	if ctx.Err() != nil {
		return errors.New("已取消登录")
	}
	if err != nil {
		return err
	}
	if g.account.Access != "" && (g.account.AccountID != a.AccountID || g.account.UserID != a.UserID) {
		return errors.New("账号与当前连接不一致。请先断开旧账号并重置密钥")
	}
	if err = g.store.saveAccount(a); err != nil {
		return errors.New("无法在本机保存授权")
	}
	g.account = a
	g.epoch++
	g.models = nil
	g.modelTime = time.Time{}
	g.modelRefreshFailed = false
	g.quota = Quota{}
	return nil
}
func (g *Gateway) CancelLogin() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.loginCancel != nil {
		g.loginCancel()
	}
}
func (g *Gateway) Disconnect() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.loginCancel != nil {
		g.loginCancel()
	}
	if err := g.store.unlink(); err != nil {
		return err
	}
	g.account = oauth.Account{}
	g.epoch++
	g.models = nil
	g.modelTime = time.Time{}
	g.modelRefreshFailed = false
	g.quota = Quota{}
	if g.server != nil {
		g.server.Close()
		g.server = nil
	}
	return nil
}
func (g *Gateway) Start(port int) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.life.Err() != nil {
		return errors.New("网关正在退出")
	}
	if port == 0 {
		port = g.port
	}
	if port < 1024 || port > 65535 || port == 1455 {
		return errors.New("端口范围为 1024–65535，请避开授权端口 1455")
	}
	if g.server != nil && port == g.port {
		return nil
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		e := fmt.Errorf("无法监听端口 %d，请检查端口占用或更换端口", port)
		if g.server == nil {
			g.problem = e.Error()
		}
		return e
	}
	if err := g.store.setPort(port); err != nil {
		listener.Close()
		return err
	}
	prev := g.server
	server := &http.Server{Handler: g, ReadHeaderTimeout: 8 * time.Second, ReadTimeout: 45 * time.Second, WriteTimeout: 16 * time.Minute, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32 << 10, ErrorLog: log.New(io.Discard, "", 0),
		BaseContext: func(net.Listener) context.Context { return g.life }}
	g.port = port
	g.problem = ""
	g.server = server
	if prev != nil {
		prev.Close()
	}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			g.mu.Lock()
			defer g.mu.Unlock()
			if g.server == server {
				g.problem = "本地监听异常停止"
				g.server = nil
			}
		}
	}()
	return nil
}
func (g *Gateway) Stop() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.server != nil {
		g.server.Close()
		g.server = nil
	}
}

// Track handlers across listener changes. Server.Close only closes connections
// and can return while a handler is still committing its usage to SQLite.
func (g *Gateway) beginRequest() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.life.Err() != nil {
		return false
	}
	g.inFlight++
	return true
}

func (g *Gateway) endRequest() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.inFlight--
	if g.inFlight == 0 && g.drained != nil {
		close(g.drained)
		g.drained = nil
	}
}

func (g *Gateway) Close() {
	g.cancel()
	g.Stop()
	g.client.CloseIdleConnections()

	g.mu.Lock()
	if g.inFlight == 0 {
		g.mu.Unlock()
		return
	}
	if g.drained == nil {
		g.drained = make(chan struct{})
	}
	drained := g.drained
	g.mu.Unlock()

	// Never hold mu while handlers finish. A stuck upstream must not prevent exit.
	select {
	case <-drained:
	case <-time.After(5 * time.Second):
	}
}
