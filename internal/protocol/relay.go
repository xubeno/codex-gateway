package protocol

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"codexgateway/internal/protocol/tokenrouter/openai"
	"codexgateway/internal/protocol/tokenrouter/sse"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	maxEvent = 16 << 20
	maxBody  = 64 << 20
)

var (
	errBroken = errors.New("上游响应无效或提前中断")
	errFailed = errors.New("上游生成失败")
	errWrite  = errors.New("客户端连接已断开")
)

type relay struct {
	w       http.ResponseWriter
	req     Request
	started bool
	chat    chatState
	usage   Usage
}

// Relay returns -1 if usage is unknown. The caller owns upstream.Body and
// the request context, and writes an HTTP error only if no output was sent.
func Relay(w http.ResponseWriter, upstream *http.Response, req Request) (int64, error) {
	usage, err := RelayWithUsage(w, upstream, req)
	return usage.Total, err
}

// RelayWithUsage reports only observed usage and safe derived totals. Check
// the returned usage even on error, as an upstream failure can still be metered.
func RelayWithUsage(w http.ResponseWriter, upstream *http.Response, req Request) (Usage, error) {
	r := &relay{w: w, req: req, usage: unknownUsage()}
	err := r.run(upstream)
	return r.usage.snapshot(), err
}

func (r *relay) run(upstream *http.Response) error {
	body := bufio.NewReader(io.LimitReader(upstream.Body, maxBody+1))
	first, _ := body.Peek(1)
	var final object
	var err error
	if strings.Contains(upstream.Header.Get("Content-Type"), "json") || string(first) == "{" {
		data, readErr := io.ReadAll(body)
		if readErr != nil || len(data) > maxBody {
			return errBroken
		}
		result := decode(data)
		if result != nil {
			r.usage.observe(data)
		}
		final = object{"type": "response.completed", "response": result}
	} else {
		final, err = r.readStream(body)
	}
	if err != nil {
		return r.fail(err)
	}
	result := obj(final["response"])
	if result == nil || result["error"] != nil {
		return r.fail(errFailed)
	}
	switch str(result["status"]) {
	case "incomplete":
		final["type"] = "response.incomplete"
	case "", "completed":
	default:
		return r.fail(errFailed)
	}
	if final["type"] == "response.incomplete" {
		result["status"] = "incomplete"
	} else if len(array(result["output"])) == 0 && !r.chat.sentText && len(r.chat.calls) == 0 {
		return r.fail(errBroken)
	}
	if result["usage"] == nil && final["usage"] != nil {
		result["usage"] = final["usage"]
	}
	switch {
	case r.req.Chat:
		err = r.finishChat(result, chatUsage(obj(result["usage"])))
	case r.req.Stream:
		err = r.event(str(final["type"]), final)
	default:
		err = r.reply(result)
	}
	if err != nil {
		return r.fail(err)
	}
	return nil
}

// A transport EOF or [DONE] is not evidence of a successful generation.
// Only the first terminal event counts, including for token accounting.
func (r *relay) readStream(body io.Reader) (object, error) {
	reader := sse.NewReaderWithOptions(body, sse.ReaderOptions{
		MaxFrameBytes:           maxEvent,
		DropUnterminatedOnError: true,
		EmitEmptyErrorEvent:     true,
	})
	var lifecycle openai.ResponseLifecycleNormalizer
	deltas := openai.NewBufferedResponseAccumulator()
	items := openai.NewResponsesStreamOutputItems()
	for reader.Scan() {
		frame := reader.Frame()
		data, kind, _ := lifecycle.Normalize(frame.Data, frame.Event)
		if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) || !json.Valid(data) {
			return nil, errBroken
		}
		r.usage.observe(data)
		if kind == "" || len(kind) > 200 || strings.ContainsAny(kind, "\r\n") {
			return nil, errBroken
		}
		// An event header may be the only discriminator on older streams.
		// TokenRouter normalizes lifecycle envelopes, but item events also
		// need a type in the data for replay and client-side SDK dispatch.
		if frame.Event != "" && !openai.IsResponseLifecycleEvent(kind) && gjson.GetBytes(data, "type").String() == "" {
			var err error
			data, err = sjson.SetBytes(data, "type", kind)
			if err != nil {
				return nil, errBroken
			}
		}
		switch kind {
		case "error", "response.failed", "response.cancelled", "response.canceled":
			return nil, errFailed
		case "response.done":
			// The lifecycle normalizer already converted every legacy done
			// event carrying a recognized status. An ambiguous done cannot
			// establish success.
			return nil, errBroken
		case "response.completed", "response.incomplete":
			data, _ = openai.NormalizeResponsesStreamingTerminalOutput(data, deltas, items, nil)
			return decode(data), nil
		case "response.output_item.done":
			items.Observe(data)
		case "response.output_text.delta", "response.output_item.added",
			"response.function_call_arguments.delta", "response.custom_tool_call_input.delta",
			"response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			var event openai.ResponsesStreamEvent
			if json.Unmarshal(data, &event) == nil {
				deltas.ProcessEvent(&event)
			}
		}
		if !r.req.Stream {
			continue
		}
		var err error
		if r.req.Chat {
			err = r.chatEvent(kind, decode(data))
		} else {
			err = r.writeEvent(kind, data)
		}
		if err != nil {
			return nil, err
		}
	}
	return nil, errBroken
}

func (r *relay) reply(value object) error {
	r.w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(r.w).Encode(value); err != nil {
		return errWrite
	}
	return nil
}

func (r *relay) event(name string, value object) error {
	if value == nil {
		return r.writeEvent(name, []byte("[DONE]"))
	}
	data, err := json.Marshal(value)
	if err != nil {
		return errBroken
	}
	return r.writeEvent(name, data)
}

func (r *relay) writeEvent(name string, data []byte) error {
	if !r.started {
		r.w.Header().Set("Content-Type", "text/event-stream")
		r.w.Header().Set("Cache-Control", "no-cache")
		r.w.Header().Set("X-Accel-Buffering", "no")
		r.started = true
	}
	if _, err := r.w.Write(sse.Append(nil, sse.Frame{Event: name, Data: data})); err != nil {
		return errWrite
	}
	if err := http.NewResponseController(r.w).Flush(); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return errWrite
	}
	return nil
}

func (r *relay) fail(err error) error {
	if r.started && err != errWrite {
		info := object{"code": "upstream_error", "message": err.Error()}
		if r.req.Chat {
			info["type"] = "server_error"
			_ = r.event("", object{"error": info})
		} else {
			info["type"] = "error"
			_ = r.event("error", info)
		}
	}
	return err
}

func count(v any) int64 {
	n, ok := v.(json.Number)
	if !ok {
		return -1
	}
	value, err := n.Int64()
	if err != nil || value < 0 {
		return -1
	}
	return value
}

// Keep the public Chat wire shape independent of private accounting. A
// missing terminal usage must not acquire synthetic details from old frames.
func chatUsage(raw object) object {
	in, out, total := count(raw["input_tokens"]), count(raw["output_tokens"]), count(raw["total_tokens"])
	if total < 0 {
		total = sumCounts(in, out)
	}
	if total < 0 {
		return nil
	}
	usage := object{"total_tokens": total}
	for name, key := range map[string]string{"input": "prompt", "output": "completion"} {
		if n := count(raw[name+"_tokens"]); n >= 0 {
			usage[key+"_tokens"] = n
		}
		if detail := raw[name+"_tokens_details"]; detail != nil {
			usage[key+"_tokens_details"] = detail
		}
	}
	return usage
}
