package service

import (
	"errors"
	"math"
	"strings"
)

type AccountRefillQuotaThreshold struct {
	MinRemaining5h float64 `json:"min_remaining_5h"`
	MinRemaining7d float64 `json:"min_remaining_7d"`
}

func validateRefillPlanQuotas(c AccountRefillConfig) error {
	if len(c.PlanQuotaThresholds) > 128 {
		return errors.New("最多配置 128 个套餐的额度阈值")
	}
	for plan, threshold := range c.PlanQuotaThresholds {
		if !validRefillPlanSetting(plan) {
			return errors.New("套餐额度阈值的套餐标识无效")
		}
		for _, value := range []float64{threshold.MinRemaining5h, threshold.MinRemaining7d} {
			if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 || value > 100 {
				return errors.New("套餐剩余额度下限须为 0–100%")
			}
		}
	}
	return nil
}

func normalizeRefillPlan(value string) string {
	original := value
	value = strings.NewReplacer(" ", "", "_", "", "-", "").Replace(strings.ToLower(strings.TrimSpace(value)))
	switch value {
	case "pro5", "pro5x", "prolite":
		return "pro5x"
	case "pro50", "pro50x":
		return "pro50x"
	case "promax":
		return "promax"
	case "pro20", "pro20x", "pro", "chatgptpro":
		return "pro20x"
	}
	if validRefillPlanID(original) {
		return original
	}
	return ""
}

func refillAccountPlan(a *Account, jobs []AccountRefillJob) string {
	if value, _ := a.Extra["refill_plan"].(string); a.Extra["import_source"] == "muze_api" && validMuzeProductID(value) {
		// Older imports recorded only the tier. Recover their exact product
		// from the matching durable order before applying a product override.
		if jobID, _ := a.Extra["refill_job_id"].(string); jobID != "" {
			for _, job := range jobs {
				if job.ID == jobID && job.AccountID == a.ID && job.Provider == refillProviderMuze && validMuzeProductID(job.muzeSKU()) {
					return job.muzeSKU()
				}
			}
		}
		return value
	}
	// Fendudu product IDs are exact catalog keys, not subscription tier aliases.
	if value, _ := a.Extra["refill_plan"].(string); (a.Extra["import_source"] == "fendudu_api" && validFenduduPlan(value)) || (a.Extra["import_source"] == "ll_api" && validLLID(value)) {
		return value
	}
	// Delivery metadata is an exact supplier ID; only credential fallbacks need
	// legacy aliases such as "pro" and "Pro Lite".
	if value, _ := a.Extra["refill_plan"].(string); validRefillPlanID(value) {
		return value
	}
	if value, _ := a.Extra["refill_plan"].(string); normalizeRefillPlan(value) != "" {
		return normalizeRefillPlan(value)
	}
	// Historical API imports have the original purchase in their durable jobs.
	if jobID, _ := a.Extra["refill_job_id"].(string); jobID != "" {
		for _, job := range jobs {
			if job.ID == jobID && job.AccountID == a.ID && job.Provider == refillProviderMuze && validMuzeProductID(job.muzeSKU()) {
				return job.muzeSKU()
			}
			if job.ID == jobID && job.AccountID == a.ID && job.activeFendudu() && validFenduduPlan(job.Plan) {
				return job.Plan
			}
			if job.ID == jobID && job.AccountID == a.ID && validRefillPlanID(job.Plan) {
				return job.Plan
			}
			if job.ID == jobID && job.AccountID == a.ID && normalizeRefillPlan(job.Plan) != "" {
				return normalizeRefillPlan(job.Plan)
			}
		}
	}
	return normalizeRefillPlan(a.GetCredential("plan_type"))
}

func refillAccountIsMuze(a *Account, jobs []AccountRefillJob) bool {
	if source, _ := a.Extra["import_source"].(string); source != "" {
		return source == "muze_api"
	}
	if jobID, _ := a.Extra["refill_job_id"].(string); jobID != "" {
		for _, job := range jobs {
			if job.ID == jobID && job.AccountID == a.ID {
				return job.Provider == refillProviderMuze
			}
		}
	}
	return false
}

func refillQuotaThreshold(c AccountRefillConfig, plan string, muze bool) AccountRefillQuotaThreshold {
	if override, ok := c.PlanQuotaThresholds[plan]; ok {
		return override
	}
	if tier := muzeTier(plan); muze && tier != "" && tier != plan {
		if override, ok := c.PlanQuotaThresholds[tier]; ok {
			return override
		}
	}
	return AccountRefillQuotaThreshold{MinRemaining5h: c.MinRemaining5h, MinRemaining7d: c.MinRemaining7d}
}
