package apicompat

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChatCompletionsToResponsesToolStringArray(t *testing.T) {
	for _, output := range []string{"tool output", "  中文\n\t{\"ok\":true}\r\n  ", strings.Repeat("x", 13824), ""} {
		for _, stream := range []bool{false, true} {
			raw, err := json.Marshal([]string{output})
			require.NoError(t, err)
			req := &ChatCompletionsRequest{
				Model: "gpt-6.2-sol", Stream: stream,
				Messages: []ChatMessage{{Role: "tool", ToolCallID: "call_original", Content: raw}},
			}
			got, err := ChatCompletionsToResponses(req)
			require.NoError(t, err)
			var items []ResponsesInputItem
			require.NoError(t, json.Unmarshal(got.Input, &items))
			require.Len(t, items, 1)
			want := output
			if want == "" {
				want = "(empty)"
			}
			require.Equal(t, "function_call_output", items[0].Type)
			require.Equal(t, "call_original", items[0].CallID)
			require.Equal(t, want, items[0].Output)
			require.Equal(t, json.RawMessage(raw), req.Messages[0].Content)
		}
	}
}

func TestChatToolContentCompatibilityBoundaries(t *testing.T) {
	for _, raw := range []string{`"text"`, `[{"type":"text","text":"text"}]`, `null`, `[null]`, `[]`, `""`} {
		t.Run("existing/"+raw, func(t *testing.T) {
			want, err := parseChatContent(json.RawMessage(raw))
			require.NoError(t, err)
			if want == "" {
				want = "(empty)"
			}
			items, err := chatToolToResponses(ChatMessage{Content: json.RawMessage(raw), ToolCallID: "call_1"})
			require.NoError(t, err)
			require.Equal(t, want, items[0].Output)
		})
	}
	for _, raw := range []string{`["one","two"]`, `["one",null]`, `["one",{"type":"text","text":"two"}]`, `[1]`, `true`, `{}`, `["text"`} {
		t.Run("invalid/"+raw, func(t *testing.T) {
			_, err := chatToolToResponses(ChatMessage{Content: json.RawMessage(raw)})
			require.ErrorContains(t, err, "parse content as string or parts array")
		})
	}
	for _, role := range []string{"user", "system", "developer", "function"} {
		t.Run("other_role/"+role, func(t *testing.T) {
			_, err := ChatCompletionsToResponses(&ChatCompletionsRequest{
				Model:    "gpt-6.2-sol",
				Messages: []ChatMessage{{Role: role, Name: "tool", Content: json.RawMessage(`["text"]`)}},
			})
			require.ErrorContains(t, err, "parse content as string or parts array")
		})
	}
}
