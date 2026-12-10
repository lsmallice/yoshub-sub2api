package service

// OpenAIForceFastExtraKey enables priority forwarding without upgrading the
// customer's billable tier. Missing values keep the existing request policy.
const OpenAIForceFastExtraKey = "openai_force_fast"

func (a *Account) IsOpenAIForceFastEnabled() bool {
	if a == nil || !a.IsOpenAI() {
		return false
	}
	enabled, _ := a.Extra[OpenAIForceFastExtraKey].(bool)
	return enabled
}
