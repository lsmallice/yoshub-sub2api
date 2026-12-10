package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type refillConfigCheckedKey struct{}

// AccountRefillConfigRevision covers local delivery settings, including the
// pre-adoption state. Usage, refreshed tokens and quota snapshots do not change it.
func AccountRefillConfigRevision(a *Account) string {
	if a == nil || !a.IsOpenAIOAuth() || a.IsShadow() {
		return ""
	}
	extra := map[string]any{}
	for _, key := range []string{
		"refill_job_id", "refill_supplier_id", "import_source", "same_account_retry_count",
		"openai_oauth_responses_websockets_v2_enabled", "openai_oauth_responses_websockets_v2_mode",
		"codex_fingerprint_mode", "codex_request_compression", "openai_responses_flatten_namespaces",
		"yoshub_manual_scheduling_priority", OpenAIPrivacyEnabledExtraKey,
		AccountExpiryManualExtraKey, AccountImportExpiryGraceExtraKey,
	} {
		extra[key] = a.Extra[key]
	}
	groups := slices.Clone(a.GroupIDs)
	slices.Sort(groups)
	if groups == nil {
		groups = []int64{}
	}
	var manualDeadline any
	if manual, _ := a.Extra[AccountExpiryManualExtraKey].(bool); manual && a.ExpiresAt != nil {
		manualDeadline = a.ExpiresAt.Unix()
	}
	data, err := json.Marshal([]any{a.ID, a.Name, a.Notes, a.Platform, a.Type, a.ProxyID,
		a.Concurrency, a.Priority, a.BillingRateMultiplier(), a.LoadFactor, a.Status,
		a.AutoPauseOnExpired, groups, extra, a.Credentials["model_mapping"], manualDeadline})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return "v1:" + hex.EncodeToString(sum[:])
}

func fenduduLocallyManaged(a *Account) bool {
	if a == nil {
		return false
	}
	job, _ := a.Extra["refill_job_id"].(string)
	return a.IsOpenAIOAuth() && !a.IsShadow() && job != "" && a.Extra["import_source"] == "fendudu_api"
}

func guardRefillAccountInput(ctx context.Context, a *Account, input *UpdateAccountInput) (*UpdateAccountInput, error) {
	if input.RefillConfigRevision != "" && input.RefillConfigRevision != AccountRefillConfigRevision(a) ||
		input.RequireRefillConfigRevision && fenduduLocallyManaged(a) && input.RefillConfigRevision == "" {
		return nil, infraerrors.Conflict("ACCOUNT_CONFIG_CHANGED", "账号配置已变化或页面版本过旧。本次未保存，请重新打开账号核对最新设置；当前填写内容已保留。")
	}
	if adminaccess.KeyIdentity(ctx) == "" || !fenduduLocallyManaged(a) || input.RefillConfigRevision != "" {
		return input, nil
	}
	// Versionless push clients may refresh the same identity's credentials, but
	// cannot reclaim local policy after adoption. Explicit API administration can
	// GET the current revision and supply it with a deliberate policy update.
	credentials := maps.Clone(a.Credentials)
	for _, key := range []string{"email", "chatgpt_account_id", "chatgpt_user_id", "organization_id"} {
		incoming, _ := input.Credentials[key].(string)
		current, _ := a.Credentials[key].(string)
		if incoming != "" && current != "" && !strings.EqualFold(strings.TrimSpace(incoming), strings.TrimSpace(current)) {
			return nil, infraerrors.Conflict("REFILL_ACCOUNT_IDENTITY_CHANGED", "补号账号身份不匹配，未修改本地账号")
		}
	}
	for _, key := range []string{"access_token", "refresh_token", "id_token", "client_id", "expires_at", "email", "chatgpt_account_id", "chatgpt_user_id", "organization_id", "plan_type"} {
		if value, ok := input.Credentials[key]; ok && value != nil && value != "" {
			credentials[key] = value
		}
	}
	return &UpdateAccountInput{Credentials: credentials}, nil
}

func (s *adminServiceImpl) guardedRefillAccountUpdate(ctx context.Context, id int64, input *UpdateAccountInput) (*Account, error) {
	run := func(txctx context.Context) (*Account, error) {
		a, err := s.accountRepo.GetByID(txctx, id)
		if err != nil {
			return nil, err
		}
		safe, err := guardRefillAccountInput(txctx, a, input)
		if err != nil {
			return nil, err
		}
		return s.UpdateAccount(context.WithValue(txctx, refillConfigCheckedKey{}, true), id, safe)
	}
	if dbent.TxFromContext(ctx) != nil {
		return run(ctx)
	}
	// The same account/group locks as adoption protect the check and every
	// subsequent write, including proxy selection and IPv6 allocation.
	return s.scopedAdminTransaction(ctx, id, false, run)
}
