package service

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Only the HTTP Responses owner may retry this request, on the same account.
// Native continuations, passthrough and other formatters keep their own policy.
type openAIReasoningRecoveryAttempt struct{ body []byte }

type openAIReasoningRecoverySignal struct {
	body    []byte
	removed int
}

func (e *openAIReasoningRecoverySignal) Error() string {
	return "upstream rejected encrypted reasoning before output"
}

func openAIReasoningRecoveryRoute(c *gin.Context, account *Account) bool {
	return c != nil && c.Request != nil && c.Request.URL != nil && account != nil &&
		account.Platform == PlatformOpenAI && !account.IsOpenAIPassthroughEnabled() &&
		GetOpenAIClientTransport(c) != OpenAIClientTransportWS && c.Request.Method == http.MethodPost &&
		strings.HasSuffix(strings.TrimRight(c.Request.URL.Path, "/"), "/responses")
}

func newOpenAIReasoningRecoveryAttempt(c *gin.Context, account *Account, body []byte, tried bool) *openAIReasoningRecoveryAttempt {
	if tried || !openAIReasoningRecoveryRoute(c, account) ||
		!gjson.GetBytes(body, "stream").Bool() || gjson.GetBytes(body, "background").Bool() ||
		strings.TrimSpace(gjson.GetBytes(body, "previous_response_id").String()) != "" {
		return nil
	}
	hasReasoning := false
	gjson.GetBytes(body, "input").ForEach(func(_, item gjson.Result) bool {
		cipher := item.Get("encrypted_content")
		hasReasoning = item.Get("type").String() == "reasoning" && cipher.Type == gjson.String && cipher.String() != ""
		return !hasReasoning
	})
	if !hasReasoning {
		return nil
	}
	return &openAIReasoningRecoveryAttempt{body: body}
}

// A destructive history edit needs a specific rejection, not an arbitrary
// diagnostic that merely quotes the error code from user input.
func isOpenAIReasoningCiphertextRejection(payload []byte) bool {
	if !gjson.ValidBytes(payload) {
		return false
	}
	code := strings.ToLower(strings.TrimSpace(extractUpstreamErrorCode(payload)))
	if code == "" {
		code = openAIStreamFailedEventErrorCode(payload)
	}
	if code == "" {
		code = strings.ToLower(strings.TrimSpace(gjson.GetBytes(payload, "code").String()))
	}
	if code == "invalid_encrypted_content" {
		return true
	}
	if code != "" && code != "thinking_signature_invalid" {
		return false
	}
	message := strings.ToLower(extractOpenAISSEErrorMessage(payload))
	return strings.Contains(message, "encrypted content") &&
		(strings.Contains(message, "could not be verified") || strings.Contains(message, "hydration failed"))
}

func (a *openAIReasoningRecoveryAttempt) rejection(c *gin.Context, payload []byte, workObserved bool) *openAIReasoningRecoverySignal {
	if a == nil || workObserved || c.Request.Context().Err() != nil ||
		openAIStreamClientOutputStarted(c, false) || SmartWSFailureDelivered(c) ||
		GetOpsCyberPolicy(c) != nil || isOpenAIContentPolicyRejection(payload) ||
		openAIReasoningRecoveryPayloadHasWork(payload) ||
		!isOpenAIReasoningCiphertextRejection(payload) {
		return nil
	}
	if value, ok := c.Get(smartWSDispatchKey); ok {
		if dispatch, ok := value.(*smartWSDispatch); ok && dispatch != nil &&
			(dispatch.reasoningReplayUnsafe.Load() || dispatch.policy.Load() != nil) {
			return nil
		}
	}
	// The WS adapter can read a failed tail before exposing the first error.
	// Any observed usage, including a zero/unknown usage object, owns that turn.
	if value, _ := c.Get(smartWSHTTPPartialKey); value != nil {
		return nil
	}
	if value, _ := c.Get(smartWSHTTPFailureKey); value != nil {
		if failure, ok := value.(*smartWSHTTPFailure); ok && failure != nil &&
			(openAIReasoningRecoveryPayloadHasWork(failure.payload) || openAIReasoningRecoveryPayloadHasWork(failure.tail) ||
				isOpenAIContentPolicyRejection(failure.tail)) {
			return nil
		}
	}
	body, removed, err := stripRejectedOpenAIReasoningCiphertext(a.body)
	if err != nil || removed == 0 {
		return nil
	}
	return &openAIReasoningRecoverySignal{body: body, removed: removed}
}

func openAIReasoningRecoveryPayloadHasWork(payload []byte) bool {
	fields := gjson.GetManyBytes(payload, "response.usage", "usage", "response.output", "output")
	for i, field := range fields {
		// response.created commonly carries usage:null and output:[]. Those
		// are empty scaffolding; any actual usage (even {}) blocks recovery.
		if !field.Exists() || field.Type == gjson.Null {
			continue
		}
		if i < 2 || !field.IsArray() || field.Get("#").Int() > 0 {
			return true
		}
	}
	return false
}

// A validation error itself is not generated output. Other output, tool starts,
// opaque reasoning and any usage object make this bounded recovery ineligible.
func openAIReasoningRecoveryFrameHasWork(payload []byte, eventType string) bool {
	if openAIReasoningRecoveryPayloadHasWork(payload) {
		return true
	}
	if eventType == "error" || eventType == "response.failed" {
		return false
	}
	if openAIStreamEventIsMetadata(eventType) {
		// Do not trust a metadata label on a frame carrying tool/output fields.
		for _, view := range []gjson.Result{gjson.ParseBytes(payload), gjson.GetBytes(payload, "response")} {
			for _, field := range []string{"item", "part", "content", "delta", "encrypted_content", "tool_calls", "call_id", "arguments", "output_text", "refusal", "result"} {
				if view.Get(field).Exists() {
					return true
				}
			}
		}
	}
	if openAIStreamDataStartsClientOutput(string(payload), eventType) {
		return true
	}
	if eventType == "response.output_item.added" {
		item := gjson.GetBytes(payload, "item")
		kind := item.Get("type").String()
		return (kind != "message" && kind != "reasoning") || item.Get("encrypted_content").String() != "" ||
			item.Get(`content.#(type=="encrypted_content")`).Exists()
	}
	return false
}

// Preserve every other input item and exact JSON numbers. Keep readable
// reasoning summaries/content; remove only an otherwise empty reasoning shell.
// Compaction and Agent/message ciphertext are never changed by this recovery.
func stripRejectedOpenAIReasoningCiphertext(body []byte) ([]byte, int, error) {
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return body, 0, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal([]byte(input.Raw), &items); err != nil {
		return nil, 0, err
	}
	kept := make([]json.RawMessage, 0, len(items))
	removed := 0
	for _, item := range items {
		view := gjson.ParseBytes(item)
		cipher := view.Get("encrypted_content")
		if view.Get("type").String() != "reasoning" || cipher.Type != gjson.String || cipher.String() == "" {
			kept = append(kept, item)
			continue
		}
		removed++
		readable := false
		for _, field := range []string{"summary", "content", "text"} {
			value := view.Get(field)
			readable = readable || (value.IsArray() && len(value.Array()) > 0) ||
				(value.IsObject() && len(value.Map()) > 0) || (value.Type == gjson.String && value.String() != "")
		}
		if !readable {
			continue
		}
		cleaned, err := sjson.DeleteBytes(item, "encrypted_content")
		if err != nil {
			return nil, 0, err
		}
		if view.Get("content").Type == gjson.Null {
			cleaned, err = sjson.DeleteBytes(cleaned, "content")
			if err != nil {
				return nil, 0, err
			}
		}
		kept = append(kept, cleaned)
	}
	if removed == 0 {
		return body, 0, nil
	}
	encoded, err := json.Marshal(kept)
	if err != nil {
		return nil, 0, err
	}
	cleaned, err := sjson.SetRawBytes(body, "input", encoded)
	return cleaned, removed, err
}

// The rejected attempt has no work or client-visible output. Discard its
// adapter evidence so a successful retry cannot be finalized as that failure.
func resetOpenAIReasoningRecoveryAttempt(c *gin.Context) {
	c.Set(openAIRequestErrorKey, false)
	c.Set(smartWSDispatchKey, nil)
	c.Set(smartWSObservationKey, nil)
	c.Set(smartWSHTTPFailureKey, nil)
	c.Set(smartWSHTTPPartialKey, nil)
	c.Set(smartWSFailureDeliveredKey, false)
	beginUpstreamResponseModelObservation(c)
}
