package service

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

// A non-nil empty value records an omitted tier. Capture before any account
// rewrite, including separately for each WebSocket turn and retry.
func requestedOpenAIServiceTier(body []byte) *string {
	tier := optionalStringValue(extractOpenAIServiceTierFromBody(body))
	return &tier
}

func openAICustomerServiceTier(apiKey *APIKey, account *Account, result *OpenAIForwardResult) string {
	upstream := optionalStringValue(result.ServiceTier)
	if account == nil || !account.IsOpenAI() {
		return upstream
	}
	var group *Group
	if apiKey != nil {
		group = apiKey.Group
	}
	if group != nil && groupSupportsOpenAIFast(group.Platform) && group.FilterOpenAIServiceTier {
		return ""
	}
	tier := upstream
	if account.IsOpenAIForceFastEnabled() {
		// Account acceleration is operator funded. Recover what this request
		// would have selected without the account's forced priority setting.
		tier = optionalStringValue(result.RequestedServiceTier)
		if group != nil {
			ctx := context.WithValue(context.Background(), ctxkey.Group, group)
			model := upstreamSentModel(result.Model, result.UpstreamModel)
			if forced := openAIGroupForcedServiceTier(ctx, account, model); forced != "" {
				tier = forced
			}
		}
		// Global filtering or an authoritative upstream downgrade can lower
		// the bill. An account upgrade can never raise it.
		tier = ResolveBillingServiceTier(tier, upstreamTierOrDefault(upstream)).Billing
	}
	if group != nil && groupSupportsOpenAIFast(group.Platform) && group.FreeOpenAIFast {
		tier = ResolveBillingServiceTier(tier, "default").Billing
	}
	return tier
}

func upstreamTierOrDefault(tier string) string {
	if tier == "" {
		return "default"
	}
	return tier
}
