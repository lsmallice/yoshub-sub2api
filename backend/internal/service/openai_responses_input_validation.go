package service

import (
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// OpenAIResponsesInputValidationError is a local request fault, never an
// upstream account failure or a reason to retry another account.
type OpenAIResponsesInputValidationError struct {
	Param   string
	Message string
}

func (e *OpenAIResponsesInputValidationError) Error() string { return e.Message }

// ValidateOpenAIResponsesInput checks an already valid JSON request without
// decoding/copying large image or tool payloads. Item schemas stay owned by
// their existing validators; this gate only checks the input container shape.
func ValidateOpenAIResponsesInput(body []byte) error {
	_, err := inspectOpenAIResponsesInput(body)
	return err
}

func inspectOpenAIResponsesInput(body []byte) (hasLegacyFields bool, validationErr error) {
	view := parseRawJSONView(body)
	if !view.IsObject() {
		return false, &OpenAIResponsesInputValidationError{Message: "Request body must be a JSON object"}
	}
	seen := false
	view.ForEach(func(key, input gjson.Result) bool {
		switch key.Str {
		case "messages", "prompt", "commands":
			hasLegacyFields = true
		}
		if !strings.EqualFold(key.Str, "input") {
			return true
		}
		if seen {
			validationErr = &OpenAIResponsesInputValidationError{Param: "input", Message: "input must not be declared more than once"}
			return false
		}
		seen = true
		// Omitted/null input is valid for prompt templates and continuation.
		// Codex's list-only wire contract is handled at the transport boundary.
		// Single objects and string/null list items are supported by existing
		// provider adapters. Do not apply Codex's narrower schema to every route.
		if input.Type == gjson.Null || input.Type == gjson.String || input.IsObject() || input.IsArray() {
			return true
		}
		validationErr = &OpenAIResponsesInputValidationError{Param: "input", Message: "input must be a string, object, array or null"}
		return false
	})
	return hasLegacyFields, validationErr
}

// NormalizeOpenAIResponsesIngressInput runs before account selection, billing
// reservations and concurrency admission. Preserve the existing legacy aliases.
func NormalizeOpenAIResponsesIngressInput(cfg *config.Config, body []byte) ([]byte, bool, error) {
	hasLegacy, err := inspectOpenAIResponsesInput(body)
	if err != nil {
		return body, false, err
	}
	if !hasLegacy {
		return body, false, nil
	}
	normalized, changed, err := normalizeOpenAIResponsesLegacyIngressWithConfig(cfg, body)
	if err != nil {
		return body, false, &OpenAIResponsesInputValidationError{
			Param: "input", Message: "Invalid legacy Responses input; use input as a string or an array of objects",
		}
	}
	if changed {
		if err := ValidateOpenAIResponsesInput(normalized); err != nil {
			return body, false, err
		}
	}
	return normalized, changed, nil
}

func openAICodexInputList(input any) (any, bool) {
	switch value := input.(type) {
	case nil:
		return []any{}, true
	case string:
		if strings.TrimSpace(value) == "" {
			return []any{}, true
		}
		return []any{map[string]any{"type": "message", "role": "user", "content": value}}, true
	case map[string]any:
		return []any{value}, true
	default:
		return input, false
	}
}

// Convert only the outgoing Codex copy. The public Responses API accepts
// strings/null, whereas ChatGPT's Codex endpoint requires a list.
func normalizeOpenAICodexInputList(body []byte) ([]byte, bool, error) {
	input := parseRawJSONView(body).Get("input")
	if input.Type == gjson.Null {
		next, err := sjson.SetRawBytes(body, "input", []byte("[]"))
		return next, err == nil, err
	}
	if input.Type == gjson.String {
		value, _ := openAICodexInputList(input.String())
		next, err := sjson.SetBytes(body, "input", value)
		return next, err == nil, err
	}
	if input.IsObject() {
		next, err := sjson.SetRawBytes(body, "input", []byte("["+input.Raw+"]"))
		return next, err == nil, err
	}
	return body, false, nil
}
