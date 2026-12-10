package service

// Plan IDs are opaque supplier identifiers. Availability and price are checked
// against the current catalog before reserving or submitting an order.
func validRefillPlanID(plan string) bool {
	if len(plan) == 0 || len(plan) > 128 {
		return false
	}
	for i, ch := range plan {
		if ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' {
			continue
		}
		if i > 0 && (ch == '_' || ch == '-' || ch == '.') {
			continue
		}
		return false
	}
	return true
}

func validRefillPlanForProvider(provider, plan string) bool {
	if provider == "" || provider == "1208" {
		return validRefillPlanID(plan)
	}
	// These adapters still map their own products to the two existing tiers.
	return (provider == refillProviderMuze || provider == refillProvider558669) && (plan == "pro5x" || plan == "pro20x")
}
