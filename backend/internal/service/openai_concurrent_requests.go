package service

import (
	"bytes"
	"net/http"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const openAIConcurrentRequestsMessage = "Too many concurrent requests"

// Intermediaries can wrap this upstream rejection in changing HTTP statuses,
// error types and codes (including authentication_error/401). Classify the
// error message, never generated output or echoed request metadata.
func isOpenAIConcurrentRequestLimit(body []byte) bool {
	match := func(message string) bool {
		return strings.Contains(strings.ToLower(message), "too many concurrent requests")
	}
	if !gjson.ValidBytes(body) {
		text := bytes.TrimSpace(body)
		// Do not scan a truncated/malformed JSON envelope as plain error text.
		return len(text) > 0 && text[0] != '{' && text[0] != '[' && match(string(text))
	}
	root := gjson.ParseBytes(body)
	if root.Type == gjson.String {
		return match(root.Str)
	}
	for _, path := range []string{"error.message", "response.error.message", "error", "response.error", "detail.message", "detail", "message"} {
		value := root.Get(path)
		if value.Type == gjson.String && match(value.Str) {
			return true
		}
	}
	return false
}

func openAIConcurrentRequestStatus(status int, body []byte) int {
	if isOpenAIConcurrentRequestLimit(body) {
		return http.StatusServiceUnavailable
	}
	return status
}

// Normalize copies for client errors and account rules. Keep the envelope,
// output and usage intact; callers retain the original body for diagnostics
// and the existing accounting/replay guards.
func openAIConcurrentRequestClientBody(body []byte) []byte {
	if !isOpenAIConcurrentRequestLimit(body) || isOpenAIContentPolicyRejection(body) {
		return body
	}
	if !gjson.ValidBytes(body) || !gjson.ParseBytes(body).IsObject() {
		return []byte(`{"error":{"type":"server_error","message":"Too many concurrent requests"}}`)
	}
	out := append([]byte(nil), body...)
	set := func(path string, value any) { out, _ = sjson.SetBytes(out, path, value) }
	found := false
	for _, path := range []string{"error", "response.error"} {
		if value := gjson.GetBytes(body, path); value.Exists() && value.Type != gjson.Null {
			if !value.IsObject() {
				set(path, map[string]any{})
			}
			set(path+".type", "server_error")
			set(path+".code", nil)
			set(path+".message", openAIConcurrentRequestsMessage)
			set(path+".status_code", http.StatusServiceUnavailable)
			if value.Get("status").Exists() {
				set(path+".status", http.StatusServiceUnavailable)
			}
			found = true
		}
	}
	if !found {
		set("error", map[string]any{"type": "server_error", "message": openAIConcurrentRequestsMessage, "status_code": http.StatusServiceUnavailable})
	}
	for _, path := range []string{"status", "status_code", "response.status_code"} {
		if value := gjson.GetBytes(body, path); value.Type == gjson.Number || (value.Type == gjson.String && value.Int() >= 400) {
			set(path, http.StatusServiceUnavailable)
		}
	}
	for _, path := range []string{"message", "detail"} {
		if gjson.GetBytes(body, path).Type == gjson.String {
			set(path, openAIConcurrentRequestsMessage)
		}
	}
	return out
}
