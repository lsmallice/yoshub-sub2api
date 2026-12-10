package service

import "context"

type accountConcurrencyWriteKey struct{}

func WithAccountConcurrencyWrite(ctx context.Context, limit *int) context.Context {
	return context.WithValue(ctx, accountConcurrencyWriteKey{}, limit)
}

// Preserve a risk cap under the row lock. An unrelated edit or token refresh
// may carry the pre-429 concurrency and must not silently restore it.
func MergeLockedAccountConcurrency(ctx context.Context, incoming, current *Account) {
	if incoming.Extra == nil {
		incoming.Extra = make(map[string]any)
	}
	delete(incoming.Extra, AccountRiskConcurrencyLimitExtraKey)
	limit, ok := schedulingQuotaNumber(current.Extra[AccountRiskConcurrencyLimitExtraKey])
	if !ok || limit <= 0 {
		return
	}
	if explicit, _ := ctx.Value(accountConcurrencyWriteKey{}).(*int); explicit != nil {
		if incoming.Concurrency <= 0 || float64(incoming.Concurrency) > limit {
			return // An explicit increase releases the risk protection.
		}
		limit = float64(incoming.Concurrency)
	}
	if incoming.Concurrency <= 0 || float64(incoming.Concurrency) > limit {
		incoming.Concurrency = int(limit)
	}
	incoming.Extra[AccountRiskConcurrencyLimitExtraKey] = limit
}
