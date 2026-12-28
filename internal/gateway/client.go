package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"codexgateway/internal/oauth"
	wire "codexgateway/internal/tokenrouter/protocol/openai"
	tr "codexgateway/internal/tokenrouter/upstream/openai"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	api          = "https://chatgpt.com/backend-api"
	responsesURL = api + "/codex/responses"
	modelsURL    = tr.DefaultCodexModelsURL
	usageURL     = api + "/wham/usage"
	clientName   = "codex-gateway"
)

var errLogin = errors.New("请在桌面应用中连接 Codex 账号")
var errChanged = errors.New("账号已断开或变更，请重新连接")

type Window struct {
	Remaining *float64
	Reset     int64
	Minutes   int
}
type Quota struct {
	Short, Long Window
	Updated     int64
}

func window(used *float64, reset, minutes *int, now int64) Window {
	var w Window
	// These bounds also reject NaN and infinities from quota headers.
	if used != nil && *used >= 0 && *used <= 100 {
		remaining := 100 - *used
		w.Remaining = &remaining
	}
	if reset != nil && *reset >= 0 && *reset <= 366*86400 {
		w.Reset = now + int64(*reset)
	}
	if minutes != nil {
		w.Minutes = *minutes
	}
	return w
}
func (g *Gateway) observe(epoch uint64, snapshot *wire.OpenAICodexUsageSnapshot) bool {
	limits := snapshot.Normalize()
	if limits == nil {
		return false
	}
	now := time.Now().Unix()
	q := Quota{Short: window(limits.Used5hPercent, limits.Reset5hSeconds, limits.Window5hMinutes, now),
		Long: window(limits.Used7dPercent, limits.Reset7dSeconds, limits.Window7dMinutes, now), Updated: now}
	if q.Short.Remaining == nil && q.Long.Remaining == nil {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.epoch != epoch {
		return false
	}
	g.quota = q
	return true
}

// Only one request can rotate the refresh token. A late 401 for an older
// access token uses the already refreshed account without rotating again.
func (g *Gateway) credentials(ctx context.Context, epoch uint64, rejected string) (oauth.Account, error) {
	g.refreshMu.Lock()
	defer g.refreshMu.Unlock()
	g.mu.Lock()
	a, current := g.account, g.epoch
	g.mu.Unlock()
	if current != epoch {
		return oauth.Account{}, errChanged
	}
	if a.Access == "" {
		return oauth.Account{}, errLogin
	}
	if (rejected != "" && rejected != a.Access) || (rejected == "" && time.Until(a.ExpiresAt) > 2*time.Minute) {
		return a, nil
	}
	if ctx.Err() != nil {
		return oauth.Account{}, ctx.Err()
	}
	// A client closing its connection must not lose a rotated refresh token.
	refreshCtx, cancel := context.WithTimeout(g.life, 30*time.Second)
	defer cancel()
	next, err := g.refresh(refreshCtx, a)
	if err != nil {
		return oauth.Account{}, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.epoch != epoch || g.account.Access != a.Access {
		return oauth.Account{}, errChanged
	}
	if err := g.store.saveAccount(next); err != nil {
		return oauth.Account{}, errors.New("更新本机授权失败，请重新连接")
	}
	g.account = next
	return next, nil
}
func authHeader(a oauth.Account) http.Header {
	return http.Header{"Authorization": []string{"Bearer " + a.Access}}
}
func identify(h http.Header, a oauth.Account) {
	h.Set("ChatGPT-Account-ID", a.AccountID)
	h.Set("User-Agent", clientName+"/1.0")
	h.Set("Originator", clientName)
}

// No target URL, header map, redirect or upstream credential comes from a client.
func (g *Gateway) exchange(ctx context.Context, epoch uint64, keyID int64, target string, payload []byte) (*http.Response, error) {
	if target != responsesURL && target != modelsURL && target != usageURL {
		return nil, errors.New("无效的上游地址")
	}
	var version string
	if target == modelsURL {
		version = catalogVersion()
	}
	var rejected string
	for attempt := 0; attempt < 2; attempt++ {
		a, err := g.credentials(ctx, epoch, rejected)
		if err != nil {
			return nil, err
		}
		build := func(c context.Context, body []byte) (*http.Request, error) {
			if target != responsesURL {
				r, err := http.NewRequestWithContext(c, http.MethodGet, target, nil)
				if err != nil {
					return nil, err
				}
				r.Header = authHeader(a)
				identify(r.Header, a)
				r.Header.Set("Accept", "application/json")
				if target == modelsURL {
					query := r.URL.Query()
					query.Set("client_version", version)
					r.URL.RawQuery = query.Encode()
					r.Header.Set("Version", version)
				}
				return r, nil
			}
			isolate := func(id int64, raw string) string { return tr.IsolateOpenAIUpstreamSessionID(id, a.AccountID, raw) }
			cache := gjson.GetBytes(body, "prompt_cache_key").String()
			if cache != "" {
				body, err = sjson.SetBytes(body, "prompt_cache_key", isolate(keyID, cache))
				if err != nil {
					return nil, errors.New("缓存标识无效")
				}
			}
			return tr.BuildResponsesRequest(c, body, cache, tr.ResponsesRequestOptions{
				URL: target, Authenticate: func(context.Context) (http.Header, error) { return authHeader(a), nil },
				ProviderHeaders: func(_ context.Context, h http.Header) error { identify(h, a); return nil },
				Originator:      func() string { return clientName }, APIKeyID: func() int64 { return keyID }, IsolateSession: isolate,
				ApplyUserAgent: func(r *http.Request) { r.Header.Set("User-Agent", clientName+"/1.0") },
			})
		}
		res, err := tr.ExchangeHTTP(ctx, payload, tr.HTTPExchangeOptions{
			StartedAt: time.Now(), FirstOutputTimeout: 90 * time.Second, RequestContext: context.WithCancel,
			Build: build, ApplyHeaders: func(http.Header) {}, Do: g.client.Do, Latency: func(time.Duration) {},
			HeaderTimeout: func() error { return context.DeadlineExceeded },
			TransportError: func(error) error {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return errors.New("连接 Codex 失败，请检查网络")
			},
		})
		if err != nil {
			return nil, err
		}
		if res.StatusCode != 401 || attempt > 0 {
			g.observe(epoch, tr.ParseCodexRateLimitHeaders(res.Header))
			return res, nil
		}
		res.Body.Close()
		rejected = a.Access
	}
	return nil, errLogin
}
func (g *Gateway) metadata(ctx context.Context, epoch uint64, target string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := g.exchange(ctx, epoch, 0, target, nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return fmt.Errorf("Codex 查询失败 (HTTP %d)", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if err != nil || json.Unmarshal(data, out) != nil {
		return errors.New("无法解析 Codex 返回的账号数据")
	}
	return nil
}
func (g *Gateway) modelsFor(ctx context.Context, epoch uint64, force bool) ([]string, error) {
	g.catalogMu.Lock()
	defer g.catalogMu.Unlock()
	g.mu.Lock()
	if g.epoch != epoch {
		g.mu.Unlock()
		return nil, errChanged
	}
	cached, fresh := g.models, !g.modelRefreshFailed && time.Since(g.modelTime) < 5*time.Minute
	g.mu.Unlock()
	if !force && fresh && len(cached) > 0 {
		return cached, nil
	}
	models, err := g.fetchModels(ctx, epoch)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.epoch != epoch {
		return nil, errChanged
	}
	g.modelRefreshFailed = err != nil
	if err != nil {
		return nil, err
	}
	g.models = models
	g.modelTime = time.Now()
	return models, nil
}

func (g *Gateway) fetchModels(ctx context.Context, epoch uint64) ([]string, error) {
	var list json.RawMessage
	if err := g.metadata(ctx, epoch, modelsURL, &list); err != nil {
		return nil, err
	}
	models, err := tr.ExtractUpstreamModelIDs(list)
	if err != nil {
		return nil, errors.New("无法解析 Codex 模型列表")
	}
	if len(models) == 0 {
		return nil, errors.New("上游目录未返回可见模型，请检查订阅或手动填写账号支持的模型名")
	}
	return models, nil
}
func (g *Gateway) fetchQuota(ctx context.Context, epoch uint64) error {
	// The upstream scalar cannot distinguish a missing or null percentage
	// from an explicit zero. Override just that field at the JSON boundary.
	type quotaWindow struct {
		wire.OpenAIRateLimitWindow
		UsedPercent *float64 `json:"used_percent"`
	}
	var usage struct {
		RateLimit *struct {
			PrimaryWindow   *quotaWindow `json:"primary_window"`
			SecondaryWindow *quotaWindow `json:"secondary_window"`
		} `json:"rate_limit"`
	}
	if err := g.metadata(ctx, epoch, usageURL, &usage); err != nil {
		return err
	}
	if usage.RateLimit == nil {
		return errors.New("账号未返回额度")
	}
	take := func(w *quotaWindow) (*float64, *int, *int) {
		if w == nil {
			return nil, nil, nil
		}
		seconds, minutes := int(w.ResetAfterSeconds), int(w.LimitWindowSeconds/60)
		if w.ResetAt > 0 {
			seconds = int(w.ResetAt - time.Now().Unix())
		}
		var reset, duration *int
		if seconds > 0 {
			reset = &seconds
		}
		if minutes > 0 {
			duration = &minutes
		}
		return w.UsedPercent, reset, duration
	}
	snapshot := &wire.OpenAICodexUsageSnapshot{}
	snapshot.PrimaryUsedPercent, snapshot.PrimaryResetAfterSeconds, snapshot.PrimaryWindowMinutes = take(usage.RateLimit.PrimaryWindow)
	snapshot.SecondaryUsedPercent, snapshot.SecondaryResetAfterSeconds, snapshot.SecondaryWindowMinutes = take(usage.RateLimit.SecondaryWindow)
	if !g.observe(epoch, snapshot) {
		return errors.New("账号未返回用量窗口")
	}
	return nil
}
func (g *Gateway) Check() error {
	g.mu.Lock()
	epoch := g.epoch
	g.mu.Unlock()
	_, modelErr := g.modelsFor(g.life, epoch, true)
	quotaErr := g.fetchQuota(g.life, epoch)
	if modelErr != nil {
		return fmt.Errorf("模型查询失败，%w", modelErr)
	}
	if quotaErr != nil {
		return fmt.Errorf("模型可用，额度查询失败，%w", quotaErr)
	}
	return nil
}
