package service

import (
	"context"
	"errors"
	"time"
)

var errRefillMissingLease = errors.New("交付缺少有效租期")

// Both download deliveries and supplier-pushed accounts use the same saved policy.
func (s *AccountRefillService) refillDeliveryInput(ctx context.Context, j *AccountRefillJob, delivery *RefillDelivery) (*CreateAccountInput, error) {
	return s.buildRefillDeliveryInput(ctx, j, delivery, false)
}

// allowExpired is used only to record a confirmed, already ended pushed order.
// Such input must never pass through the normal account activation path.
func (s *AccountRefillService) buildRefillDeliveryInput(ctx context.Context, j *AccountRefillJob, delivery *RefillDelivery, allowExpired bool) (*CreateAccountInput, error) {
	pushTime := time.Now()
	if err := j.DeliveryConfig.IPv6Rotation.validate(); err != nil {
		return nil, err
	}
	healthDuration := j.DeliveryConfig.ExpiryMode == "health_duration"
	if healthDuration && (j.DeliveryConfig.HealthDurationMinutes < 1 || j.DeliveryConfig.HealthDurationMinutes > 525600) {
		return nil, errors.New("健康时长须为 1–525600 的整数分钟")
	}
	if err := validateRefillDelivery(delivery); err != nil {
		return nil, err
	}
	a := delivery.Accounts[0]
	credentials := map[string]any{}
	for _, key := range []string{"access_token", "refresh_token", "id_token", "client_id", "expires_at", "email", "chatgpt_account_id", "chatgpt_user_id", "organization_id", "plan_type"} {
		if value, ok := a.Credentials[key].(string); ok && value != "" {
			credentials[key] = value
		}
	}
	if value, ok := a.Credentials["expires_at"].(float64); ok {
		credentials["expires_at"] = value
	}
	if credentials["access_token"] == nil {
		return nil, errors.New("交付缺少接入凭据")
	}
	deadline := a.ExpiresAt
	if j.ExpiresAt != nil && (deadline == nil || *j.ExpiresAt < *deadline) {
		deadline = j.ExpiresAt
	}
	if deadline == nil || *deadline <= 0 || *deadline > 253402214399 || (!allowExpired && *deadline <= time.Now().Unix()) {
		return nil, errRefillMissingLease
	}
	if j.DeliveryConfig.ExpiryMode == "fixed" && j.DeliveryConfig.FixedExpiresAt != nil && *j.DeliveryConfig.FixedExpiresAt < *deadline {
		deadline = j.DeliveryConfig.FixedExpiresAt
	}
	if !allowExpired && *deadline <= time.Now().Unix() {
		return nil, errors.New("指定截止时间已过期")
	}
	extra := map[string]any{"same_account_retry_count": j.DeliveryConfig.sameAccountRetryCount(), "refill_job_id": j.ID, "refill_supplier_id": j.SupplierID, "import_source": "llmrefund_api",
		"refill_plan":            j.Plan,
		"codex_fingerprint_mode": j.DeliveryConfig.FingerprintMode, "openai_oauth_responses_websockets_v2_enabled": j.DeliveryConfig.WSMode != "off", "openai_oauth_responses_websockets_v2_mode": j.DeliveryConfig.WSMode}
	if j.Provider == refillProviderFendudu {
		extra["import_source"] = "fendudu_api"
	}
	if j.Provider == refillProviderMuze {
		extra["import_source"] = "muze_api"
		extra["refill_plan"] = j.muzeSKU()
	}
	if j.Provider == refillProvider558669 {
		extra["import_source"] = "558669_api"
		extra["refill_delivery_version"] = j.DeliveryVersion
	}
	if j.Provider == refillProviderLL {
		extra["import_source"] = "ll_api"
		extra["refill_delivery_version"] = j.DeliveryVersion
	}
	if j.DeliveryConfig.OpenAIResponsesFlattenNamespaces != nil && *j.DeliveryConfig.OpenAIResponsesFlattenNamespaces {
		extra["openai_responses_flatten_namespaces"] = true
	}
	// Write false explicitly so adoption also clears a supplier's enabled default.
	extra["codex_request_compression"] = j.DeliveryConfig.CodexRequestCompression != nil && *j.DeliveryConfig.CodexRequestCompression
	graceMinutes := AccountImportExpiryOffsetMinutes
	if j.ExpiryGraceMinutes != nil {
		graceMinutes = *j.ExpiryGraceMinutes
	}
	deadline, extra = ImportedAccountExpiryWithGrace(deadline, extra, graceMinutes)
	if healthDuration && !allowExpired {
		// The committed account and refill_job_id are the recovery anchor; a
		// retry reuses that account instead of creating another relative deadline.
		healthDeadline := pushTime.Add(time.Duration(j.DeliveryConfig.HealthDurationMinutes) * time.Minute).Unix()
		deadline = &healthDeadline
		extra[AccountExpiryManualExtraKey] = true
		extra[AccountImportExpiryGraceExtraKey] = 0
	}
	// The supplier lease is independent of a locally shortened deadline.
	if a.ExpiresAt != nil {
		extra[AccountSourceExpiryExtraKey] = *a.ExpiresAt
	}
	if j.ExpiresAt != nil {
		extra[AccountSourceExpiryExtraKey] = *j.ExpiresAt
	}
	estimatedLL := j.Provider == refillProviderLL && j.SupplierExpiresAt == nil && j.LLReceiptExpiresAt != nil
	if j.Provider == "" || j.Provider == refillProvider558669 || (j.Provider == refillProviderLL && !estimatedLL && j.SupplierExpiresAt == nil) {
		// 1208 may send the supplier lease only with the delivered account.
		if source, ok := extra[AccountSourceExpiryExtraKey].(int64); ok && source > 0 && source <= 253402214399 {
			j.SupplierExpiresAt = &source
		}
	}
	extra[AccountSourceExpiryOriginExtraKey] = "supplier_api"
	if estimatedLL {
		extra[AccountSourceExpiryOriginExtraKey] = "supplier_estimate"
		extra[AccountSourceExpiryExtraKey] = *j.LLReceiptExpiresAt
	} else if j.Provider == refillProviderLL && j.SupplierExpiresAt != nil {
		extra[AccountSourceExpiryExtraKey] = *j.SupplierExpiresAt
	}
	extra[AccountSourceExpiryCheckedExtraKey] = time.Now().UTC().Format(time.RFC3339)
	if len(j.DeliveryConfig.ModelMapping) > 0 {
		credentials["model_mapping"] = j.DeliveryConfig.ModelMapping
	}
	email, _ := credentials["email"].(string)
	name := a.Name
	if name == "" {
		name = email
	}
	if name == "" {
		name = "补号 " + j.SupplierID
	}
	expires := time.Unix(*deadline, 0)
	if j.DeliveryConfig.NameTemplate != "" {
		name = refillTemplate(j.DeliveryConfig.NameTemplate, name, email, j.SupplierID, j.Plan, pushTime, expires)
	}
	var notes *string
	if j.DeliveryConfig.NotesTemplate != "" {
		n := refillTemplate(j.DeliveryConfig.NotesTemplate, a.Name, email, j.SupplierID, j.Plan, pushTime, expires)
		notes = &n
	}
	autoPause := j.DeliveryConfig.AutoPauseOnExpired || healthDuration
	var proxyID *int64
	if !allowExpired && !j.DeliveryConfig.allocatesProxyAtSave() {
		var err error
		proxyID, err = s.selectProxy(ctx, j.DeliveryConfig)
		if err != nil {
			return nil, err
		}
	}
	var load *int
	if j.DeliveryConfig.LoadFactor > 0 {
		v := j.DeliveryConfig.LoadFactor
		load = &v
	}
	// Start disabled until all delivery settings and bindings have committed.
	input := &CreateAccountInput{Name: name, Notes: notes, Platform: PlatformOpenAI, Type: AccountTypeOAuth, Credentials: credentials, Extra: extra,
		PrivacyEnabled: j.DeliveryConfig.PrivacyEnabled,
		GroupIDs:       j.DeliveryGroupIDs, Concurrency: j.Concurrency, Priority: j.DeliveryConfig.Priority, RateMultiplier: &j.DeliveryConfig.RateMultiplier, LoadFactor: load,
		ExpiresAt: deadline, AutoPauseOnExpired: &autoPause, ProxyID: proxyID, InitiallyInactive: true, SkipDefaultGroupBind: true}

	if !allowExpired {
		input.IPv6Rotation = j.DeliveryConfig.IPv6Rotation
	}
	return input, nil
}

func (d AccountRefillDeliveryConfig) allocatesProxyAtSave() bool {
	switch d.ProxyMode {
	case "random", "ovh_ipv6", "ovh_ipv6_backup", "ovh_ipv6_next":
		return true
	default:
		return false
	}
}
