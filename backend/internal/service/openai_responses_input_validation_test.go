package service

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestValidateOpenAIResponsesInput(t *testing.T) {
	for _, tc := range []struct {
		name, body, invalidParam string
	}{
		{"text", `{"input":"hello"}`, ""},
		{"empty_text", `{"input":""}`, ""},
		{"list", `{"input":[{"role":"user","content":"hello"}]}`, ""},
		{"empty_list", `{"input":[]}`, ""},
		{"null", `{"input":null}`, ""},
		{"continuation", `{"previous_response_id":"resp_1"}`, ""},
		{"prompt_template", `{"prompt":{"id":"pmpt_1"}}`, ""},
		{"tool_and_reasoning", `{"input":[{"type":"reasoning","encrypted_content":"opaque"},{"type":"function_call_output","call_id":"call_1","output":"hello"}]}`, ""},
		{"single_object", `{"input":{"role":"user","content":"hello"}}`, ""},
		{"number", `{"input":123}`, "input"},
		{"true", `{"input":true}`, "input"},
		{"false", `{"input":false}`, "input"},
		{"null_item", `{"input":[null]}`, ""},
		{"text_item", `{"input":["hello"]}`, ""},
		{"provider_item_schema", `{"input":[{"role":"user","content":"hello"},42]}`, ""},
		{"duplicate", `{"input":[],"input":false}`, "input"},
		{"escaped_duplicate", `{"input":[],"inpu\u0074":true}`, "input"},
		{"case_duplicate", `{"input":[],"Input":[]}`, "input"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateOpenAIResponsesInput([]byte(tc.body))
			if tc.invalidParam == "" {
				require.NoError(t, err)
				return
			}
			var inputErr *OpenAIResponsesInputValidationError
			require.ErrorAs(t, err, &inputErr)
			require.Equal(t, tc.invalidParam, inputErr.Param)
		})
	}
	for _, body := range []string{`[]`, `null`, `"hello"`, `42`} {
		require.EqualError(t, ValidateOpenAIResponsesInput([]byte(body)), "Request body must be a JSON object")
	}
}

func TestNormalizeOpenAIResponsesIngressInput_LegacyCompatibility(t *testing.T) {
	for _, body := range []string{
		`{"model":"gpt-5.1","messages":[{"role":"user","content":"hello"}],"service_tier":"priority"}`,
		`{"model":"gpt-5.1","prompt":"hello","service_tier":"priority"}`,
	} {
		out, changed, err := NormalizeOpenAIResponsesIngressInput(nil, []byte(body))
		require.NoError(t, err)
		require.True(t, changed)
		require.Contains(t, gjson.GetBytes(out, "input").String(), "hello")
		require.Equal(t, "priority", gjson.GetBytes(out, "service_tier").String())
	}
	// A legacy alias must not hide an explicitly malformed native input.
	_, _, err := NormalizeOpenAIResponsesIngressInput(nil, []byte(`{"input":false,"prompt":"hello"}`))
	require.Error(t, err)
	_, _, err = NormalizeOpenAIResponsesIngressInput(nil, []byte(`{"messages":[42]}`))
	var inputErr *OpenAIResponsesInputValidationError
	require.ErrorAs(t, err, &inputErr)
}

func TestResponsesInputGuard_LargeBodyPreserved(t *testing.T) {
	body := largeNativeResponsesBody(45 << 20)
	original := bytes.Clone(body)
	out, changed, err := NormalizeOpenAIResponsesIngressInput(nil, body)
	require.NoError(t, err)
	require.False(t, changed)
	require.True(t, &body[0] == &out[0], "native lists must not be copied")
	require.True(t, bytes.Equal(original, body))
	out, changed, err = normalizeOpenAICodexInputList(body)
	require.NoError(t, err)
	require.False(t, changed)
	require.True(t, &body[0] == &out[0])
}

func TestCodexInputList_AllOutboundBuilders(t *testing.T) {
	svc := &OpenAIGatewayService{}
	oauth := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	apiKey := &Account{Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	for _, tc := range []struct {
		name, body, want string
	}{
		{"text", `{"input":" hello "}`, `[{"type":"message","role":"user","content":" hello "}]`},
		{"empty_text", `{"input":" "}`, `[]`},
		{"null", `{"input":null}`, `[]`},
		{"omitted", `{}`, `[]`},
		{"list", `{"input":[{"role":"user","content":"hello"}]}`, `[{"role":"user","content":"hello"}]`},
		{"object", `{"input":{"type":"message","role":"user","content":"hello"}}`, `[{"type":"message","role":"user","content":"hello"}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(tc.body[:len(tc.body)-1] + `,"model":"gpt-5.1","service_tier":"priority","previous_response_id":"resp_1","opaque":9007199254740993}`)
			if tc.body == `{}` {
				body = bytes.Replace(body, []byte(`{,`), []byte(`{`), 1)
			}
			for _, normalize := range []func([]byte) ([]byte, bool, error){
				normalizeOpenAICodexInputList,
				func(body []byte) ([]byte, bool, error) { return normalizeOpenAIPassthroughOAuthBody(body, false) },
			} {
				out, _, err := normalize(body)
				require.NoError(t, err)
				require.JSONEq(t, tc.want, gjson.GetBytes(out, "input").Raw)
				require.Equal(t, "priority", gjson.GetBytes(out, "service_tier").String())
				require.Equal(t, "resp_1", gjson.GetBytes(out, "previous_response_id").String())
				require.Equal(t, "9007199254740993", gjson.GetBytes(out, "opaque").Raw)
			}
			var req map[string]any
			require.NoError(t, decodeOpenAIJSONUseNumber(body, &req))
			payload := svc.buildOpenAIWSCreatePayload(req, oauth)
			encoded, err := json.Marshal(payload["input"])
			require.NoError(t, err)
			require.JSONEq(t, tc.want, string(encoded))
			public := svc.buildOpenAIWSCreatePayload(req, apiKey)
			require.Equal(t, req["input"], public["input"], "public API key protocol must retain the original shape")
			applyCodexOAuthTransform(req, false, false)
			require.IsType(t, []any{}, req["input"])
		})
	}
}

func BenchmarkResponsesInputGuard(b *testing.B) {
	for _, tc := range []struct {
		name string
		size int
	}{
		{"4KiB", 4 << 10},
		{"64KiB", 64 << 10},
		{"1MiB", 1 << 20},
		{"45MiB", 45 << 20},
	} {
		b.Run(tc.name, func(b *testing.B) {
			body := largeNativeResponsesBody(tc.size)
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, changed, err := NormalizeOpenAIResponsesIngressInput(nil, body); err != nil || changed {
					b.Fatalf("changed=%v err=%v", changed, err)
				}
			}
		})
	}
}
