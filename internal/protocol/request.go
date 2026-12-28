// Package protocol translates the public Responses and Chat Completions
// envelopes. It has no access to account credentials or upstream addresses.
package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode"

	"codexgateway/internal/protocol/tokenrouter/openai"
)

type Request struct {
	Payload      []byte
	Model        string
	Stream       bool
	Chat         bool
	includeUsage bool
}

type object = map[string]any

func str(v any) string  { s, _ := v.(string); return s }
func obj(v any) object  { o, _ := v.(object); return o }
func array(v any) []any { a, _ := v.([]any); return a }

func decode(data []byte) object {
	// Preserve numeric literals inside tool schemas and caller-supplied JSON.
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var o object
	if d.Decode(&o) != nil || d.Decode(new(any)) != io.EOF {
		return nil
	}
	return o
}

// Prepare always asks for the upstream event stream. Relay collects the
// terminal response for clients that requested a single JSON document.
func Prepare(body []byte, chat bool) (Request, error) {
	in := decode(body)
	if in == nil {
		return Request{}, errors.New("请求体必须是 JSON 对象")
	}
	model := strings.TrimSpace(str(in["model"]))
	if model == "" || len(model) > 160 || strings.IndexFunc(model, unicode.IsControl) != -1 || strings.Contains(model, " ") {
		return Request{}, errors.New("请指定有效的 model")
	}
	stream, ok := in["stream"].(bool)
	if !ok && in["stream"] != nil {
		return Request{}, errors.New("stream 必须是布尔值")
	}
	if in["previous_response_id"] != nil || in["conversation"] != nil {
		return Request{}, errors.New("不支持服务端续接，请在请求中携带历史消息")
	}
	if in["background"] == true {
		return Request{}, errors.New("不支持后台任务")
	}
	if chat {
		if err := fromChat(in); err != nil {
			return Request{}, err
		}
	} else {
		openai.NormalizeOpenAIOAuthResponsesCompatibilityFields(in)
	}
	if text, ok := in["input"].(string); ok {
		in["input"] = []any{object{"type": "message", "role": "user", "content": text}}
	}
	if len(array(in["input"])) == 0 {
		return Request{}, errors.New("请提供 input 文本或非空消息数组")
	}
	for _, item := range array(in["input"]) {
		if obj(item) == nil {
			return Request{}, errors.New("input 数组中的每一项必须是对象")
		}
	}
	if _, ok := in["instructions"].(string); !ok && in["instructions"] != nil {
		return Request{}, errors.New("instructions 必须是字符串")
	}
	normalizeCodex(in)
	if strings.TrimSpace(str(in["instructions"])) == "" {
		in["instructions"] = "You are a helpful assistant."
	}
	// Codex does not accept the Chat sampling / length parameters. Only
	// copy known Responses options, never arbitrary client-specific fields.
	out := object{
		"model": model, "instructions": in["instructions"], "input": in["input"],
		"store": false, "stream": true,
	}
	for _, key := range []string{"tools", "tool_choice", "parallel_tool_calls", "reasoning",
		"text", "include", "service_tier", "prompt_cache_key"} {
		if value := in[key]; value != nil {
			out[key] = value
		}
	}
	payload, err := json.Marshal(out)
	if err != nil {
		return Request{}, errors.New("请求内容无法转换")
	}
	if len(array(out["tools"])) != 0 {
		payload, _, err = openai.SanitizeToolParameterTypes(payload)
		if err != nil {
			return Request{}, errors.New("工具参数定义无法转换")
		}
	}
	includeUsage := obj(in["stream_options"])["include_usage"] == true
	return Request{Payload: payload, Model: model, Stream: stream, Chat: chat, includeUsage: includeUsage}, nil
}

// Use TokenRouter's decoded OAuth transforms after mapping the public Chat
// wire format. Keep the caller's short call IDs so tool replies round-trip.
func normalizeCodex(in object) {
	continuation := openai.NeedsToolContinuation(in)
	openai.NormalizeCodexTools(in)
	openai.NormalizeCodexToolChoice(in)
	for _, tool := range array(in["tools"]) {
		// Once migrated, remove the redundant Chat wrapper.
		if fn := obj(tool); fn["type"] == "function" && str(fn["name"]) != "" {
			delete(fn, "function")
		}
	}
	openai.ExtractSystemMessagesFromInput(in, true)
	openai.EnsureCodexReasoningInclude(in)
	openai.NormalizeOpenAIResponseFormatSchemas(in)
	items, _ := openai.NormalizeCodexToolRoleMessages(array(in["input"]))
	items, _ = openai.NormalizeCodexMessageContentText(items)
	in["input"] = openai.FilterCodexInputWithOptions(items, openai.CodexInputFilterOptions{
		PreserveReferences: continuation,
		PreserveCallIDs:    true,
	})
}

func fromChat(in object) error {
	if in["n"] != nil && in["n"] != json.Number("1") {
		return errors.New("只支持单个 Chat 结果")
	}
	msgs := array(in["messages"])
	if len(msgs) == 0 {
		return errors.New("messages 必须是非空数组")
	}
	var input []any
	for _, raw := range msgs {
		m := obj(raw)
		role := str(m["role"])
		switch role {
		case "tool":
			if str(m["tool_call_id"]) == "" || m["content"] == nil {
				return errors.New("工具结果缺少 tool_call_id 或 content")
			}
			output, err := content(m["content"], false)
			if err != nil {
				return err
			}
			input = append(input, object{"type": "function_call_output", "call_id": m["tool_call_id"], "output": output})
			continue
		case "system":
			role = "developer"
		case "developer", "user", "assistant":
		default:
			return errors.New("不支持此消息角色")
		}
		if m["content"] != nil {
			parts, err := content(m["content"], role == "assistant")
			if err != nil {
				return err
			}
			input = append(input, object{"type": "message", "role": role, "content": parts})
		} else if len(array(m["tool_calls"])) == 0 {
			return errors.New("消息缺少 content")
		}
		for _, item := range array(m["tool_calls"]) {
			call := obj(item)
			fn := obj(call["function"])
			_, valid := fn["arguments"].(string)
			if role != "assistant" || str(call["id"]) == "" || str(fn["name"]) == "" || !valid {
				return errors.New("无效的工具调用记录")
			}
			input = append(input, object{"type": "function_call", "call_id": call["id"],
				"name": fn["name"], "arguments": fn["arguments"]})
		}
	}
	in["input"] = input
	if in["tools"] != nil {
		tools := array(in["tools"])
		if tools == nil {
			return errors.New("tools 必须是数组")
		}
		for _, raw := range tools {
			fn := obj(obj(raw)["function"])
			if obj(raw)["type"] != "function" || str(fn["name"]) == "" {
				return errors.New("Chat 仅支持具名函数工具")
			}
		}
	}
	if choice := obj(in["tool_choice"]); choice != nil && str(obj(choice["function"])["name"]) == "" {
		return errors.New("tool_choice 缺少函数名")
	}
	if effort := str(in["reasoning_effort"]); effort != "" {
		in["reasoning"] = object{"effort": effort}
	}
	if format := obj(in["response_format"]); format != nil {
		if schema := obj(format["json_schema"]); schema != nil {
			schema["type"] = "json_schema"
			format = schema
		}
		in["text"] = object{"format": format}
	}
	return nil
}

func content(value any, assistant bool) (any, error) {
	if s, ok := value.(string); ok {
		return s, nil
	}
	parts := array(value)
	if len(parts) == 0 {
		return nil, errors.New("消息内容必须是文本或非空数组")
	}
	for i, raw := range parts {
		part := obj(raw)
		switch str(part["type"]) {
		case "text":
			part["type"] = "input_text"
			if assistant {
				part["type"] = "output_text"
			}
		case "image_url":
			img := obj(part["image_url"])
			if assistant || str(img["url"]) == "" {
				return nil, errors.New("图片输入无效")
			}
			image := object{"type": "input_image", "image_url": img["url"]}
			if detail := str(img["detail"]); detail != "" {
				image["detail"] = detail
			}
			parts[i] = image
		default:
			return nil, errors.New("仅支持文本和图片消息")
		}
	}
	return parts, nil
}
