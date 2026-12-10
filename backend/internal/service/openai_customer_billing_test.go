package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
)

func testBillsOpenAIFastAtStandard(key *APIKey, account *Account, upstream string) bool {
	rank, _ := serviceTierCostRank(upstream)
	billed := openAICustomerServiceTier(key, account, &OpenAIForwardResult{ServiceTier: &upstream})
	billedRank, _ := serviceTierCostRank(billed)
	return rank > 1 && billedRank == 1
}

// Real policy rewriting -> RecordUsage -> wallet/key quota. For the same
// customer request, account Force Fast must never change the user's bill.
func TestOpenAICustomerBillingPolicyMatrix(t *testing.T) {
	for _, filter := range []bool{false, true} {
		for _, forced := range []bool{false, true} {
			for _, free := range []bool{false, true} {
				for _, accountFast := range []bool{false, true} {
					for _, client := range []string{"", "fast", "priority", "ultrafast", "flex"} {
						t.Run(fmt.Sprintf("filter=%t/groupFast=%t/free=%t/accountFast=%t/client=%s", filter, forced, free, accountFast, client), func(t *testing.T) {
							repo := &openAIRecordUsageLogRepoStub{inserted: true}
							users := &openAIRecordUsageUserRepoStub{}
							svc := newOpenAIRecordUsageServiceForTest(repo, users, &openAIRecordUsageSubRepoStub{}, nil)
							key := openAIRecordUsageAPIKeyWithGroup(svc, 94, true)
							key.GroupID, key.Group.Platform, key.Group.RateMultiplier = i64p(94), PlatformOpenAI, 0.14
							key.Group.Hydrated, key.Group.Status = true, StatusActive
							key.Group.FilterOpenAIServiceTier, key.Group.ForceOpenAIFast, key.Group.FreeOpenAIFast = filter, forced, free
							key.Quota = 10
							quota := &openAIRecordUsageAPIKeyQuotaStub{}
							account := &Account{ID: 3, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{OpenAIForceFastExtraKey: accountFast}}
							body := []byte(fmt.Sprintf(`{"model":"gpt-6.2-sol","service_tier":%q}`, client))
							ctx := context.WithValue(context.Background(), ctxkey.Group, key.Group)
							out, err := svc.applyOpenAIFastPolicyToBody(ctx, account, "gpt-6.2-sol", body)
							require.NoError(t, err)
							result := &OpenAIForwardResult{Model: "gpt-6.2-sol", RequestID: t.Name(), ServiceTier: extractOpenAIServiceTierFromBody(out),
								RequestedServiceTier: requestedOpenAIServiceTier(body), UpstreamResponseServiceTier: "default",
								Usage: OpenAIUsage{InputTokens: 294406, CacheReadInputTokens: 279680, OutputTokens: 812}}
							require.NoError(t, svc.RecordUsage(ctx, &OpenAIRecordUsageInput{Result: result, APIKey: key, User: &User{ID: 2}, Account: account, APIKeyService: quota,
								PricingAt: time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)}))
							factor := 1.0
							if !filter {
								if forced || client == "fast" || client == "priority" {
									factor = 2
								}
								if !forced && client == "ultrafast" {
									factor = 3
									if accountFast {
										factor = 2
									}
								}
								if !forced && client == "flex" {
									factor = 0.5
								}
								if free && factor > 1 {
									factor = 1
								}
							}
							// NewAPI: >272000, cached tokens count, the whole request uses long rates.
							want := (14726*4e-6 + 279680*0.2e-6 + 812*15e-6) * factor
							log := repo.lastLog
							require.True(t, log.LongContextBillingApplied)
							require.InDelta(t, want, log.TotalCost, 1e-12)
							require.InDelta(t, want*0.14, users.lastAmount, 1e-12)
							require.InDelta(t, want*0.14, quota.lastAmount, 1e-12)
							require.InDelta(t, log.TotalCost*log.RateMultiplier, log.ActualCost, 1e-12)
							require.InDelta(t, log.TotalCost, log.InputCost+log.CacheReadCost+log.OutputCost, 1e-12)
							require.NotNil(t, log.AccountStatsCost, "no-channel account costs must be independent")
							upstreamFactor := factor
							if accountFast {
								upstreamFactor = 2
							} else if free && !filter {
								if forced || client == "fast" || client == "priority" {
									upstreamFactor = 2
								}
								if !forced && client == "ultrafast" {
									upstreamFactor = 3
								}
							}
							require.InDelta(t, (14726*2e-6+279680*0.1e-6+812*10e-6)*upstreamFactor, *log.AccountStatsCost, 1e-12)
						})
					}
				}
			}
		}
	}
}

func TestOpenAICustomerBillingScreenshotReconciliation(t *testing.T) {
	for _, tt := range []struct {
		name                    string
		usage                   OpenAIUsage
		fast                    bool
		total, actual, upstream float64
	}{
		{"14927209", OpenAIUsage{InputTokens: 150554, CacheReadInputTokens: 135424, OutputTokens: 305}, true, 0.0468524, 0.006559336, 0.0937048},
		{"14927190", OpenAIUsage{InputTokens: 294406, CacheReadInputTokens: 279680, OutputTokens: 812}, false, 0.12702, 0.0177828, 0.06554},
		{"14923358", OpenAIUsage{InputTokens: 420484, CacheReadInputTokens: 414336, OutputTokens: 189}, false, 0.1102942, 0.015441188, 0.0556196},
	} {
		t.Run(tt.name, func(t *testing.T) {
			repo := &openAIRecordUsageLogRepoStub{inserted: true}
			billing := &openAIRecordUsageBillingRepoStub{}
			svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(repo, billing, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
			key := openAIRecordUsageAPIKeyWithGroup(svc, 94, true)
			key.GroupID, key.Group.Platform, key.Group.RateMultiplier, key.Group.FilterOpenAIServiceTier = i64p(94), PlatformOpenAI, 0.14, true
			tier := ""
			if tt.fast {
				tier = "priority"
			}
			require.NoError(t, svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
				Result: &OpenAIForwardResult{RequestID: tt.name, Model: "gpt-6.2-sol", ServiceTier: &tier, Usage: tt.usage},
				APIKey: key, User: &User{ID: 2}, Account: &Account{ID: 3, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Extra: map[string]any{OpenAIForceFastExtraKey: tt.fast}},
			}))
			require.InDelta(t, tt.total, repo.lastLog.TotalCost, 1e-12)
			require.InDelta(t, tt.actual, repo.lastLog.ActualCost, 1e-12)
			require.InDelta(t, tt.upstream, *repo.lastLog.AccountStatsCost, 1e-12)
			require.Equal(t, 1, billing.calls)
			require.InDelta(t, QuantizeUsageBillingAmount(tt.actual), billing.lastCmd.BalanceCost, 1e-12)
		})
	}
}
