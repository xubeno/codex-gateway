package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"codexgateway/internal/protocol"
	"codexgateway/internal/tokenrouter/apikey"
	tr "codexgateway/internal/tokenrouter/upstream/openai"
)

func send(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}
func fail(w http.ResponseWriter, status int, code, message string) {
	send(w, status, map[string]any{"error": map[string]string{"type": code, "message": message, "code": code}})
}

type writer struct {
	http.ResponseWriter
	started bool
}

func (w *writer) WriteHeader(status int)      { w.started = true; w.ResponseWriter.WriteHeader(status) }
func (w *writer) Write(p []byte) (int, error) { w.started = true; return w.ResponseWriter.Write(p) }
func (w *writer) Flush()                      { w.started = true; _ = http.NewResponseController(w.ResponseWriter).Flush() }
func (w *writer) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (g *Gateway) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if !g.beginRequest() {
		fail(w, http.StatusServiceUnavailable, "gateway_closed", "网关正在退出")
		return
	}
	defer g.endRequest() // Runs after the deferred usage write.
	if r.URL.Path == "/health" && r.Method == http.MethodGet {
		send(w, 200, map[string]bool{"ok": true})
		return
	}
	models := r.URL.Path == "/v1/models"
	chat := r.URL.Path == "/v1/chat/completions"
	if !models && !chat && r.URL.Path != "/v1/responses" {
		fail(w, 404, "not_found", "接口不存在")
		return
	}
	if models && r.Method != "GET" || !models && r.Method != "POST" {
		fail(w, 405, "method_not_allowed", "请求方法错误")
		return
	}
	if r.URL.Query().Has("key") || r.URL.Query().Has("api_key") {
		fail(w, 400, "api_key_in_query_deprecated", "请将 Key 放入 Authorization 请求头")
		return
	}
	g.mu.Lock()
	epoch := g.epoch
	connected := g.account.Access != ""
	g.mu.Unlock()
	key, ok := g.store.authenticate(apikey.Credential(r.Header))
	if !ok {
		fail(w, 401, "invalid_api_key", "网关密钥无效或已停用")
		return
	}
	if !connected {
		fail(w, 503, "account_required", errLogin.Error())
		return
	}
	select {
	case g.slots <- struct{}{}:
		defer func() { <-g.slots }()
	default:
		w.Header().Set("Retry-After", "2")
		fail(w, 429, "rate_limit_error", "并发已满，请稍后重试")
		return
	}
	if models {
		list, err := g.modelsFor(r.Context(), epoch, false)
		if err != nil {
			fail(w, 502, "model_list_failed", err.Error())
			return
		}
		data := []any{}
		for _, id := range list {
			data = append(data, map[string]any{"id": id, "object": "model", "created": 0, "owned_by": "openai"})
		}
		send(w, 200, map[string]any{"object": "list", "data": data})
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16<<20))
	if err != nil {
		fail(w, 413, "invalid_request_error", "请求体不可读或超过 16 MiB")
		return
	}
	request, err := protocol.Prepare(body, chat)
	if err != nil {
		fail(w, 400, "invalid_request_error", err.Error())
		return
	}
	start := time.Now()
	rec := Record{Route: strings.TrimPrefix(r.URL.Path, "/v1/"), Model: request.Model,
		KeyID: key.ID, Key: key.Name, Status: 502,
		Tokens: -1, Input: -1, Output: -1, Cached: -1, Reasoning: -1}
	defer func() {
		rec.Millis = time.Since(start).Milliseconds()
		if err := g.store.record(rec); err != nil {
			g.mu.Lock()
			g.problem = "写入本地统计失败"
			g.mu.Unlock()
		}
	}()
	ctx, stop := context.WithTimeout(r.Context(), 15*time.Minute)
	defer stop()
	res, err := g.exchange(ctx, epoch, key.ID, responsesURL, request.Payload)
	if err != nil {
		rec.Detail = err.Error()
		if errors.Is(err, context.DeadlineExceeded) {
			rec.Status = 504
			rec.Detail = "等待 Codex 超时"
		}
		fail(w, rec.Status, "upstream_error", rec.Detail)
		return
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		rec.Status, rec.Detail = upstreamError(w, res)
		fail(w, rec.Status, "upstream_error", rec.Detail)
		return
	}
	output := &writer{ResponseWriter: w}
	usage, err := protocol.RelayWithUsage(output, res, request)
	rec.Tokens, rec.Input, rec.Output = usage.Total, usage.Input, usage.Output
	rec.Cached, rec.Reasoning = usage.Cached, usage.Reasoning
	if err != nil {
		rec.Detail = err.Error()
		if r.Context().Err() != nil {
			rec.Status = 499
			rec.Detail = "客户端已断开"
			return
		}
		if !output.started {
			fail(w, 502, "upstream_error", rec.Detail)
		}
		return
	}
	rec.Status = 200
}
func upstreamError(w http.ResponseWriter, res *http.Response) (int, string) {
	status := res.StatusCode
	switch status {
	case 401:
		return 502, "授权已失效，请在桌面应用中重新登录"
	case 403:
		return 403, "上游拒绝请求，请检查订阅和模型权限"
	case 429:
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		seconds, err := strconv.Atoi(res.Header.Get("Retry-After"))
		if err != nil || seconds <= 0 {
			now := time.Now()
			if t := tr.ParseUsageLimitResetTime(raw, time.Now); t != nil {
				seconds = int(*t - now.Unix())
			} else if t := tr.OpenAI429ResetTime(tr.ParseCodexRateLimitHeaders(res.Header), time.Now, func(string, ...any) {}); t != nil {
				seconds = int(t.Unix() - now.Unix())
			}
		}
		if seconds > 0 && seconds <= 366*86400 {
			w.Header().Set("Retry-After", strconv.Itoa(seconds))
		}
		return 429, "上游速率或订阅额度已达上限"
	case 400, 404, 422:
		return status, "上游未接受该模型或请求参数"
	default:
		if status >= 500 && status <= 599 {
			return status, "Codex 服务暂不可用"
		}
		return 502, fmt.Sprintf("上游响应异常 (HTTP %d)", status)
	}
}
