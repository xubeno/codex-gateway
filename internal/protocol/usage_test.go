package protocol

import (
	"math"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUsageFields(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want Usage
	}{
		{"inclusive counts", `{"input_tokens":100,"output_tokens":15,"input_tokens_details":{"cached_tokens":80},"output_tokens_details":{"reasoning_tokens":9}}`, Usage{115, 100, 15, 80, 9}},
		{"chat", `{"prompt_tokens":50,"completion_tokens":17,"total_tokens":67,"prompt_tokens_details":{"cached_tokens":9},"completion_tokens_details":{"reasoning_tokens":6}}`, Usage{67, 50, 17, 9, 6}},
		{"zeroes", `{"total_tokens":0,"input_tokens":0,"output_tokens":0,"input_tokens_details":{"cached_tokens":0},"output_tokens_details":{"reasoning_tokens":0}}`, Usage{0, 0, 0, 0, 0}},
		{"nested zero wins", `{"input_tokens":5,"prompt_tokens":6,"output_tokens":1,"input_tokens_details":{"cached_tokens":0},"prompt_tokens_details":{"cached_tokens":2},"cached_tokens":4}`, Usage{6, 5, 1, 0, -1}},
		{"missing details", `{"input_tokens":10,"output_tokens":0,"input_tokens_details":{"cache_write_tokens":7},"output_tokens_details":{}}`, Usage{10, 10, 0, -1, -1}},
		{"missing output", `{"input_tokens":42,"cache_read_input_tokens":11}`, Usage{-1, 42, -1, 11, -1}},
		{"missing input", `{"total_tokens":15,"output_tokens":10,"prompt_cache_hit_tokens":2}`, Usage{15, -1, 10, 2, -1}},
		{"prompt partition", `{"prompt_cache_hit_tokens":7,"prompt_cache_miss_tokens":3,"completion_tokens":4}`, Usage{14, 10, 4, 7, -1}},
		{"total only", `{"total_tokens":7}`, Usage{7, -1, -1, -1, -1}},
		{"no usage", `null`, Usage{-1, -1, -1, -1, -1}},
		{"contradictory cache", `{"input_tokens":5,"cached_tokens":10}`, Usage{-1, 5, -1, -1, -1}},
		{"invalid", `{"total_tokens":true,"input_tokens":"7","output_tokens":-2,"cached_tokens":1.5,"reasoning_tokens":null}`, Usage{-1, -1, -1, -1, -1}},
		{"too large", `{"input_tokens":9223372036854775808,"output_tokens":1e1000,"total_tokens":99999999999999999999}`, Usage{-1, -1, -1, -1, -1}},
		{"sum overflow", `{"input_tokens":9223372036854775807,"output_tokens":1}`, Usage{-1, math.MaxInt64, 1, -1, -1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := `{"output":[{"type":"message","content":[{"text":"OK"}]}],"usage":` + tc.raw + `}`
			w := httptest.NewRecorder()
			got, err := RelayWithUsage(w, upstream(data), Request{})
			if err != nil || got != tc.want {
				t.Fatalf("got %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

func TestUsageAcrossEvents(t *testing.T) {
	const early = "data: " + `{"type":"response.in_progress","response":{"usage":{"input_tokens":100,"output_tokens":1,"total_tokens":101,"input_tokens_details":{"cached_tokens":75}}}}` + "\n\n"
	const final = "data: " + `{"type":"response.completed","usage":{"output_tokens":1},"response":{"id":"resp_1","output":[{"type":"message","content":[{"text":"OK"}]}],"usage":{"output_tokens":15,"output_tokens_details":{"reasoning_tokens":8}}}}` + "\n\n"
	for _, req := range []Request{{}, {Stream: true}, {Chat: true}, {Chat: true, Stream: true}} {
		w := httptest.NewRecorder()
		got, err := RelayWithUsage(w, upstream(early+early+final+final), req)
		if err != nil || got != (Usage{115, 100, 15, 75, 8}) {
			t.Fatalf("sparse or repeated usage %+v %v", got, err)
		}
		if req.Chat && strings.Contains(w.Body.String(), `"usage"`) {
			t.Fatal("private accounting altered Chat output")
		}
	}
}

func TestUsageOnFailureAndIncomplete(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		failure    bool
		want       Usage
	}{
		{"aborted", delta, true, Usage{-1, -1, -1, -1, -1}},
		{"usage before EOF", "data: " + `{"type":"response.in_progress","usage":{"prompt_tokens":5}}` + "\n\n" + delta, true, Usage{-1, 5, -1, -1, -1}},
		{"failed JSON", `{"status":"failed","error":{"message":"sensitive"},"usage":{"input_tokens":3,"output_tokens":0}}`, true, Usage{3, 3, 0, -1, -1}},
		{"failed SSE", delta + "data: " + `{"type":"response.failed","response":{"error":{"message":"sensitive"},"usage":{"prompt_tokens":10,"completion_tokens":4,"cached_tokens":2}}}` + "\n\n", true, Usage{14, 10, 4, 2, -1}},
		{"cancelled", "data: " + `{"type":"response.cancelled","usage":{"total_tokens":0}}` + "\n\n", true, Usage{0, -1, -1, -1, -1}},
		{"incomplete", "data: " + `{"type":"response.incomplete","response":{"status":"incomplete","usage":{"input_tokens":10,"output_tokens":3,"output_tokens_details":{"reasoning_tokens":2}}}}` + "\n\n", false, Usage{13, 10, 3, -1, 2}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			got, err := RelayWithUsage(w, upstream(tc.data), Request{Stream: true})
			if (err != nil) != tc.failure || got != tc.want || strings.Contains(w.Body.String(), "sensitive") {
				t.Fatalf("got %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}
