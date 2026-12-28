package protocol

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPrepareResponses(t *testing.T) {
	req, err := Prepare([]byte(`{
		"model":"test", "input":"hello", "instructions":"custom", "temperature":0,
		"store":true, "include":["reasoning.encrypted_content"], "arbitrary":"never"
	}`), false)
	if err != nil {
		t.Fatal(err)
	}
	body := decode(req.Payload)
	if req.Stream || req.Chat || req.Model != "test" || body["store"] != false || body["stream"] != true ||
		body["instructions"] != "custom" || obj(array(body["input"])[0])["content"] != "hello" ||
		body["include"] == nil || body["temperature"] != nil || body["arbitrary"] != nil {
		t.Fatalf("unexpected request: %+v %s", req, req.Payload)
	}
}

func TestPrepareChat(t *testing.T) {
	req, err := Prepare([]byte(`{
	  "model":"test", "stream":true, "n":1, "reasoning_effort":"high",
	  "response_format":{"type":"json_schema","json_schema":{"name":"reply","schema":{"type":"object"}}},
	  "messages":[
	    {"role":"system","content":"example"},
	    {"role":"user","content":[{"type":"text","text":"what?"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AA==","detail":"low"}}]},
	    {"role":"assistant","content":null,"tool_calls":[{"id":"c_1","type":"function","function":{"name":"test","arguments":"{}"}}]},
	    {"role":"tool","tool_call_id":"c_1","content":"yes"}
	  ], "tools":[{"type":"function","function":{"name":"test","parameters":{"type":"object"}}}],
	  "tool_choice":{"type":"function","function":{"name":"test"}}
	}`), true)
	if err != nil {
		t.Fatal(err)
	}
	body := decode(req.Payload)
	items := array(body["input"])
	if !req.Stream || !req.Chat || len(items) != 4 || obj(items[0])["role"] != "developer" ||
		obj(array(obj(items[1])["content"])[1])["type"] != "input_image" ||
		obj(items[2])["type"] != "function_call" || obj(items[3])["type"] != "function_call_output" ||
		obj(array(body["tools"])[0])["name"] != "test" || obj(body["tool_choice"])["name"] != "test" ||
		obj(body["reasoning"])["effort"] != "high" || obj(obj(body["text"])["format"])["name"] != "reply" {
		t.Fatalf("unexpected mapping: %s", req.Payload)
	}
}

func TestInvalidRequest(t *testing.T) {
	for _, data := range []string{
		`{"input":"x"}`, `{"model":"test","input":[]}`, `{"model":"test","input":"x"} true`,
		`{"model":"test","stream":"true","input":"x"}`, `{"model":"test","input":"x","previous_response_id":"id"}`,
		`{"model":"test","messages":[null]}`, `{"model":"test","messages":[{"role":"user","content":"x"}],"n":2}`,
		`{"model":"test","messages":[{"role":"tool","content":"x"}]}`,
	} {
		if _, err := Prepare([]byte(data), strings.Contains(data, "messages")); err == nil {
			t.Errorf("unexpected acceptance: %s", data)
		}
	}
}

func upstream(data string) *http.Response {
	h := http.Header{}
	if strings.HasPrefix(data, "{") {
		h.Set("Content-Type", "application/json; charset=utf-8")
	} else {
		h.Set("Content-Type", "text/event-stream; charset=utf-8")
	}
	return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader(data))}
}

const (
	answer   = `{"id":"resp_1","output":[{"type":"message","content":[{"text":"hello"}]}],"usage":{"input_tokens":2,"output_tokens":3,"input_tokens_details":{"cached_tokens":1}}}`
	delta    = "data: " + `{"type":"response.output_text.delta","delta":"hello"}` + "\r\n\r\n"
	terminal = "event: response.completed\r\ndata: {\"response\":\r\ndata: " + answer + "}\r\n\r\n"
)

func TestRelay(t *testing.T) {
	for _, data := range []string{answer, ": ping\n\n" + delta + terminal + terminal} {
		for _, req := range []Request{{}, {Stream: true}, {Chat: true}, {Chat: true, Stream: true, includeUsage: true}} {
			req.Model = "test"
			rec := httptest.NewRecorder()
			n, err := Relay(rec, upstream(data), req)
			body := rec.Body.String()
			if err != nil || n != 5 || !strings.Contains(body, "hello") || rec.Flushed != req.Stream {
				t.Fatalf("%+v tokens %d error %v response %s", req, n, err, body)
			}
			if req.Chat {
				if !strings.Contains(body, `"prompt_tokens":2`) || !strings.Contains(body, `"cached_tokens":1`) ||
					strings.Count(body, "hello") != 1 || strings.Contains(body, "[DONE]") != req.Stream {
					t.Fatalf("invalid chat reply: %s", body)
				}
			} else if req.Stream && strings.Count(body, "event: response.completed") != 1 {
				t.Fatalf("incorrect terminal count: %s", body)
			}
		}
	}
}

func TestChatTools(t *testing.T) {
	const data = `data: {"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","name":"example","call_id":"call_1","arguments":""}}

data: {"type":"response.function_call_arguments.delta","output_index":2,"delta":"{"}

data: {"type":"response.function_call_arguments.delta","output_index":2,"delta":"}"}

data: {"type":"response.function_call_arguments.done","output_index":2,"arguments":"{}"}

data: {"type":"response.output_item.done","output_index":2,"item":{"type":"function_call","name":"example","call_id":"call_1","arguments":"{}"}}

data: {"type":"response.completed","response":{"id":"resp_1","output":[]}}

`
	for _, stream := range []bool{false, true} {
		rec := httptest.NewRecorder()
		tokens, err := Relay(rec, upstream(data), Request{Chat: true, Stream: stream})
		out := rec.Body.String()
		if tokens != -1 || err != nil || strings.Count(out, "call_1") != 1 || !strings.Contains(out, `"finish_reason":"tool_calls"`) {
			t.Fatalf("missing tools %d %v %s", tokens, err, out)
		}
		if stream && (!strings.Contains(out, `"arguments":"{"`) || strings.Contains(out, `"arguments":"{}"`)) {
			t.Fatalf("broken tool deltas: %s", out)
		}
	}
}

func TestRelayFailures(t *testing.T) {
	failure := "data: " + `{"type":"response.failed","response":{"error":{"message":"sensitive"}}}` + "\n\n"
	for _, bad := range []string{failure, "data: [DONE]\n\n", "data: {}\n\n", "", "data: nonsense\n\n"} {
		for _, chat := range []bool{false, true} {
			for _, prefix := range []string{"", delta} {
				rec := httptest.NewRecorder()
				n, err := Relay(rec, upstream(prefix+bad), Request{Chat: chat, Stream: true})
				out := rec.Body.String()
				if n != -1 || err == nil || strings.Contains(out, "sensitive") || strings.Contains(out, "[DONE]") ||
					(prefix == "" && out != "") || (prefix != "" && !strings.Contains(out, "upstream_error")) {
					t.Fatalf("bad error handling: %d %v %s", n, err, out)
				}
			}
		}
	}
}

func TestSparseFinalAndChatUsage(t *testing.T) {
	const sparse = delta + "data: " + `{"type":"response.completed","response":{"id":"resp_1","usage":{"total_tokens":4}}}` + "\n\n"
	for _, input := range []string{
		`{"model":"x","messages":[{"role":"user","content":"x"}]}`,
		`{"model":"x","messages":[{"role":"user","content":"x"}],"stream":true}`,
		`{"model":"x","messages":[{"role":"user","content":"x"}],"stream":true,"stream_options":{"include_usage":true}}`,
	} {
		req, err := Prepare([]byte(input), true)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		total, err := Relay(rec, upstream(sparse), req)
		body := rec.Body.String()
		if err != nil || total != 4 || strings.Count(body, "hello") != 1 {
			t.Fatalf("invalid sparse reply %v %d %s", err, total, body)
		}
		if strings.Contains(body, `"choices":[]`) != strings.Contains(input, "include_usage") {
			t.Fatalf("unexpected usage chunk: %s", body)
		}
	}
}

func TestIncompleteAndCancellation(t *testing.T) {
	const partial = `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[]}`
	rec := httptest.NewRecorder()
	if _, err := Relay(rec, upstream(partial), Request{Chat: true}); err != nil ||
		!strings.Contains(rec.Body.String(), `"finish_reason":"length"`) {
		t.Fatalf("unexpected partial response: %v %s", err, rec.Body.String())
	}
	for _, invalid := range []string{`{"status":"cancelled","output":[]}`, `{"output":[]}`, "{}"} {
		rec = httptest.NewRecorder()
		if _, err := Relay(rec, upstream(invalid), Request{}); err == nil || rec.Body.Len() != 0 {
			t.Fatalf("unexpected success: %s", rec.Body.String())
		}
	}
}

type closedClient struct{ *httptest.ResponseRecorder }

func (closedClient) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestWriteFailure(t *testing.T) {
	_, err := Relay(closedClient{httptest.NewRecorder()}, upstream(delta+terminal), Request{Stream: true})
	if !errors.Is(err, errWrite) {
		t.Fatal("disconnected client did not stop relay")
	}
}

func TestCodexHistoryAndTools(t *testing.T) {
	id := strings.Repeat("x", 100)
	req, err := Prepare([]byte(`{
	  "model":"test", "reasoning":{"effort":"high"},
	  "prompt":[
	    {"role":"system","content":"answer briefly"},
	    {"type":"reasoning","id":"rs_1","encrypted_content":"opaque"},
	    {"type":"function_call","name":"abc","call_id":"`+id+`","arguments":"{}"},
	    {"role":"tool","tool_call_id":"`+id+`","content":"ok"}
	  ],
	  "tools":[{"type":"function","function":{"name":"abc","parameters":{"type":null}}}],
	  "tool_choice":{"type":"function","function":{"name":"abc"}}
	}`), false)
	if err != nil {
		t.Fatal(err)
	}
	body := decode(req.Payload)
	items := array(body["input"])
	if len(items) != 3 || body["instructions"] != "answer briefly" ||
		obj(items[0])["id"] != nil || obj(items[0])["encrypted_content"] != "opaque" ||
		obj(items[0])["summary"] == nil || !strings.Contains(string(req.Payload), "reasoning.encrypted_content") {
		t.Fatalf("inline history lost: %s", req.Payload)
	}
	callID := str(obj(items[1])["call_id"])
	if !strings.HasPrefix(callID, "fc_") || len(callID) != 64 || obj(items[2])["call_id"] != callID ||
		obj(items[2])["type"] != "function_call_output" || obj(body["tool_choice"])["name"] != "abc" ||
		obj(obj(array(body["tools"])[0])["parameters"])["type"] != "object" {
		t.Fatalf("invalid tool migration: %s", req.Payload)
	}
}

func TestCodexItemReplay(t *testing.T) {
	// Out-of-order and replaced snapshots take precedence over an upstream
	// terminal event with fewer output items than delivered during the turn.
	const wire = "\ufeff" + `event: response.output_item.done
data: {"output_index":2,"item":{"type":"message","id":"old"}}

data: {"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_a"}}

data: {"type":"response.output_item.done","output_index":2,"item":{"type":"message","id":"msg_b","content":[{"text":"new"}]}}

event: response.done
data: {"object":"response","id":"resp_123","status":"completed","output":[{"id":"incomplete"}]}`
	rec := httptest.NewRecorder()
	_, err := Relay(rec, upstream(wire), Request{})
	if err != nil {
		t.Fatal(err)
	}
	result := decode(rec.Body.Bytes())
	parts := array(result["output"])
	if result["id"] != "resp_123" || len(parts) != 2 || obj(parts[0])["id"] != "rs_a" || obj(parts[1])["id"] != "msg_b" {
		t.Fatalf("failed to reconstruct terminal: %s", rec.Body.String())
	}
}

func TestCodexToolDeltasWithoutDoneItems(t *testing.T) {
	const wire = `data: {"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","name":"fn","call_id":"call_1"}}

data: {"type":"response.function_call_arguments.delta","output_index":1,"delta":"{"}

data: {"type":"response.function_call_arguments.delta","output_index":1,"delta":"}"}

data: {"type":"response.completed","response":{"id":"resp_1","output":[]}}

`
	rec := httptest.NewRecorder()
	_, err := Relay(rec, upstream(wire), Request{Chat: true})
	if err != nil || !strings.Contains(rec.Body.String(), `"arguments":"{}"`) || !strings.Contains(rec.Body.String(), "call_1") {
		t.Fatalf("sparse tool call: %v %s", err, rec.Body.String())
	}
}
