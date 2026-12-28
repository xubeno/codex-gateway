package protocol

import (
	"strconv"
	"strings"
	"time"
)

type chatState struct {
	id       string
	created  int64
	sentText bool
	calls    map[string]*toolCall
	slots    map[int64]*toolCall
}

type toolCall struct {
	index int
	args  bool
}

func (r *relay) chatEvent(kind string, event object) error {
	switch kind {
	case "response.created":
		return r.beginChat(obj(event["response"]))
	case "response.output_text.delta", "response.refusal.delta":
		if delta := str(event["delta"]); delta != "" {
			if err := r.beginChat(nil); err != nil {
				return err
			}
			r.chat.sentText = true
			return r.chunk(object{"content": delta}, "", nil)
		}
	case "response.output_item.added", "response.output_item.done":
		if item := obj(event["item"]); item["type"] == "function_call" {
			return r.streamTool(item, count(event["output_index"]))
		}
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		call := r.chat.slots[count(event["output_index"])]
		if call == nil {
			return errBroken
		}
		if kind == "response.function_call_arguments.done" {
			return r.streamArgs(call, str(event["arguments"]), true)
		}
		return r.streamArgs(call, str(event["delta"]), false)
	}
	return nil
}

func (r *relay) beginChat(result object) error {
	if r.chat.id != "" {
		return nil
	}
	r.chat.id = str(result["id"])
	if r.chat.id == "" {
		r.chat.id = "chatcmpl-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	}
	r.chat.created = count(result["created_at"])
	if r.chat.created <= 0 {
		r.chat.created = time.Now().Unix()
	}
	if r.req.Stream {
		return r.chunk(object{"role": "assistant", "content": ""}, "", nil)
	}
	return nil
}

func (r *relay) chunk(delta object, finish string, usage object) error {
	var reason any
	if finish != "" {
		reason = finish
	}
	out := object{"object": "chat.completion.chunk", "id": r.chat.id, "created": r.chat.created, "model": r.req.Model}
	if usage != nil {
		out["choices"] = []any{}
		out["usage"] = usage
	} else {
		out["choices"] = []any{object{"index": 0, "delta": delta, "finish_reason": reason}}
	}
	return r.event("", out)
}

// Output slots can also contain reasoning or messages, so generate a separate
// dense Chat index for each function. Terminal snapshots repeat the same calls.
func (r *relay) streamTool(item object, slot int64) error {
	id, name := str(item["call_id"]), str(item["name"])
	if id == "" || name == "" {
		return errBroken
	}
	if err := r.beginChat(nil); err != nil {
		return err
	}
	if r.chat.calls == nil {
		r.chat.calls = make(map[string]*toolCall)
		r.chat.slots = make(map[int64]*toolCall)
	}
	call := r.chat.calls[id]
	if call == nil {
		call = &toolCall{index: len(r.chat.calls)}
		r.chat.calls[id] = call
		tool := object{"index": call.index, "id": id, "type": "function", "function": object{"name": name, "arguments": ""}}
		if err := r.chunk(object{"tool_calls": []any{tool}}, "", nil); err != nil {
			return err
		}
	}
	r.chat.slots[slot] = call
	return r.streamArgs(call, str(item["arguments"]), true)
}

func (r *relay) streamArgs(call *toolCall, args string, snapshot bool) error {
	if args == "" || (snapshot && call.args) {
		return nil
	}
	call.args = true
	tool := object{"index": call.index, "function": object{"arguments": args}}
	return r.chunk(object{"tool_calls": []any{tool}}, "", nil)
}

func (r *relay) finishChat(result, usage object) error {
	var text strings.Builder
	var tools []any
	for i, raw := range array(result["output"]) {
		item := obj(raw)
		switch item["type"] {
		case "message":
			for _, part := range array(item["content"]) {
				text.WriteString(str(obj(part)["text"]))
				text.WriteString(str(obj(part)["refusal"]))
			}
		case "function_call":
			if r.req.Stream {
				if err := r.streamTool(item, int64(i)); err != nil {
					return err
				}
			} else {
				if str(item["call_id"]) == "" || str(item["name"]) == "" {
					return errBroken
				}
				tools = append(tools, object{"id": item["call_id"], "type": "function",
					"function": object{"name": item["name"], "arguments": str(item["arguments"])}})
			}
		}
	}
	reason := "stop"
	switch {
	case result["status"] == "incomplete":
		reason = "length"
		if obj(result["incomplete_details"])["reason"] == "content_filter" {
			reason = "content_filter"
		}
	case len(tools) > 0 || len(r.chat.calls) > 0:
		reason = "tool_calls"
	case text.Len() == 0 && !r.chat.sentText:
		return errBroken
	}
	if err := r.beginChat(result); err != nil {
		return err
	}
	if !r.req.Stream {
		msg := object{"role": "assistant", "content": nil}
		if text.Len() > 0 {
			msg["content"] = text.String()
		}
		if len(tools) > 0 {
			msg["tool_calls"] = tools
		}
		out := object{
			"id": r.chat.id, "object": "chat.completion", "created": r.chat.created, "model": r.req.Model,
			"choices": []any{object{"index": 0, "message": msg, "finish_reason": reason}},
		}
		if usage != nil {
			out["usage"] = usage
		}
		return r.reply(out)
	}
	if text.Len() > 0 && !r.chat.sentText {
		if err := r.chunk(object{"content": text.String()}, "", nil); err != nil {
			return err
		}
	}
	if err := r.chunk(object{}, reason, nil); err != nil {
		return err
	}
	if r.req.includeUsage && usage != nil {
		if err := r.chunk(nil, "", usage); err != nil {
			return err
		}
	}
	return r.event("", nil)
}
