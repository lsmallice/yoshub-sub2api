package service

import "strings"

// Plan IDs are opaque supplier identifiers. Availability and price are checked
// against the current catalog before reserving or submitting an order.
func validRefillPlanID(plan string) bool {
	if len(plan) == 0 || len(plan) > 128 || plan == "constructor" || plan == "prototype" {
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

// Shared overrides accept catalog IDs from every supplier, including dotted
// 1208 IDs, while rejecting reserved map keys and credential-shaped values.
func validRefillPlanSetting(plan string) bool {
	return (validRefillPlanID(plan) || validFenduduPlan(plan)) &&
		!fenduduAPIKeyPattern.MatchString(plan) && !strings.HasPrefix(strings.ToLower(plan), "tk_") && !strings.HasPrefix(strings.ToLower(plan), "mk_")
}
