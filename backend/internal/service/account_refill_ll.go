package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"strings"
	"time"
)

type LLRefillLimits struct {
	MaxUnitPriceCents int64 `json:"max_unit_price_cents"`
	DailyMaxCents     int64 `json:"daily_max_cents"`
}

func (c AccountRefillConfig) limitsLL() LLRefillLimits {
	if c.LL != nil {
		return *c.LL
	}
	return LLRefillLimits{} // Spending limits must be chosen explicitly.
}

func (c AccountRefillConfig) validateLL() error {
	l := c.limitsLL()
	if l.MaxUnitPriceCents < 0 || l.MaxUnitPriceCents > 1e9 || l.DailyMaxCents < 0 || l.DailyMaxCents > 1e9 {
		return errors.New("LL 人民币预算无效")
	}
	if c.needsAutomaticProvider(refillProviderLL) && (l.MaxUnitPriceCents <= 0 || l.DailyMaxCents <= 0) {
		return errors.New("请先设置 LL 单价上限和每日人民币预算")
	}
	return nil
}

type llRefillState struct {
	BaseURL        string                     `json:"base_url"`
	FundingMode    string                     `json:"funding_mode"`
	EncryptedToken string                     `json:"encrypted_token,omitempty"`
	TokenHash      string                     `json:"token_hash,omitempty"`
	Products       []LLProduct                `json:"products"`
	Wallet         *LLWallet                  `json:"wallet"`
	CheckedAt      *time.Time                 `json:"checked_at"`
	RetryAt        time.Time                  `json:"retry_at"`
	CatalogRetryAt time.Time                  `json:"catalog_retry_at"`
	Usage          map[string]int64           `json:"usage_cents,omitempty"`
	Requests       map[string]llRequestBudget `json:"requests,omitempty"`
}

type llRequestBudget struct {
	Window time.Time `json:"window"`
	Count  int       `json:"count"`
}

type llRequestReservationError struct{ cause error }

func (e *llRequestReservationError) Error() string {
	return "LL 请求额度保存失败，未发送请求"
}
func (e *llRequestReservationError) Unwrap() error { return e.cause }

type LLRefillView struct {
	TokenConfigured bool        `json:"token_configured"`
	BaseURL         string      `json:"base_url"`
	FundingMode     string      `json:"funding_mode"`
	Products        []LLProduct `json:"products"`
	Wallet          *LLWallet   `json:"wallet"`
	CheckedAt       *time.Time  `json:"checked_at"`
	DailyCents      int64       `json:"daily_cents"`
	ReservedCents   int64       `json:"reserved_cents"`
}

func (state *accountRefillState) viewLL() LLRefillView {
	f := state.LL
	baseURL := f.BaseURL
	if baseURL == "" && f.EncryptedToken == "" {
		baseURL = defaultLLBaseURL
	}
	day := time.Now().In(refillTimezone).Format("2006-01-02")
	var reserved int64
	for _, j := range state.Jobs {
		if j.Provider == refillProviderLL && j.pending() && !j.BudgetReleased && j.SupplierID == "" && j.LLOrder != nil && j.CreatedAt.In(refillTimezone).Format("2006-01-02") == day {
			reserved += j.LLOrder.ExpectedPriceCents
		}
	}
	return LLRefillView{f.EncryptedToken != "", baseURL, f.FundingMode, f.Products, f.Wallet, f.CheckedAt, f.Usage[day], reserved}
}

func validLLFunding(mode string) bool { return mode == "auto" || mode == "self" || mode == "shared" }

func (s *AccountRefillService) llClient(state *accountRefillState, persist func() error) llProvider {
	if s.ll != nil {
		return s.ll
	}
	p := newHTTPLLProvider(state.LL.BaseURL)
	p.beforeRequest = func(ctx context.Context) error {
		err := s.reserveLLRequest(ctx, state, persist)
		if err != nil {
			var remote *refillProviderError
			if !errors.As(err, &remote) {
				return &llRequestReservationError{cause: err}
			}
		}
		return err
	}
	return p
}

// Called under the shared refill advisory lock; reservations survive blue/green
// handoff and are summed across group rules using the same customer API key.
func (s *AccountRefillService) reserveLLRequest(ctx context.Context, state *accountRefillState, persist func() error) error {
	now := time.Now()
	window := now.UTC().Truncate(time.Minute)
	digest := sha256.Sum256([]byte(state.LL.BaseURL + "\n" + state.LL.TokenHash))
	key := hex.EncodeToString(digest[:])
	count := 0
	add := func(other accountRefillState) {
		b := other.LL.Requests[key]
		if !b.Window.Before(window) {
			count += b.Count
		}
	}
	add(*state)
	if stores, ok := s.rootService().store.(AccountRefillGroupStore); ok {
		rows, err := stores.ListRules(ctx)
		if err != nil {
			return err
		}
		for id, raw := range rows {
			if id == s.ruleGroupID {
				continue
			}
			other, err := decodeAccountRefillState(raw)
			if err != nil {
				return err
			}
			add(other)
		}
	}
	if count >= 50 {
		return &refillProviderError{code: 429, retryAfter: refillMax(time.Second, time.Until(window.Add(time.Minute)))}
	}
	if state.LL.Requests == nil {
		state.LL.Requests = map[string]llRequestBudget{}
	}
	for id, b := range state.LL.Requests {
		if b.Window.Before(window) {
			delete(state.LL.Requests, id)
		}
	}
	b := state.LL.Requests[key]
	if !b.Window.Equal(window) {
		b = llRequestBudget{Window: window}
	}
	b.Count++
	state.LL.Requests[key] = b
	return persist()
}

func (s *AccountRefillService) ConfigureLL(ctx context.Context, base, token, mode string, revision int64) error {
	var err error
	base, err = normalizeLLBaseURL(base)
	if err != nil {
		return err
	}
	token = strings.TrimSpace(token)
	if token != "" && !validLLToken(token) {
		return invalidManualRefill("LL 客户密钥须为有效的 mk_ 密钥")
	}
	if !validLLFunding(mode) {
		return invalidManualRefill("LL 付款来源无效")
	}
	return withAccountRefillConfigLock(ctx, s.store, 60*time.Second, func(raw string, save func(string) error) error {
		state, err := decodeAccountRefillState(raw)
		if err != nil {
			return err
		}
		if state.Revision != revision {
			return invalidManualRefill("配置已被其他页面修改，请刷新后保存")
		}
		if token == "" {
			if base != state.LL.BaseURL {
				return invalidManualRefill("更换 LL 商城地址必须重新填写客户密钥")
			}
			token, err = s.encryptor.Decrypt(state.LL.EncryptedToken)
		}
		if err != nil || !validLLToken(token) {
			return invalidManualRefill("请填写有效的 LL 客户密钥")
		}
		digest := sha256.Sum256([]byte(token))
		hash := hex.EncodeToString(digest[:])
		for _, j := range state.Jobs {
			if j.Provider == refillProviderLL && (j.pending() || j.needsLLSync(time.Now())) && (base != state.LL.BaseURL || hash != state.LL.TokenHash) {
				return invalidManualRefill("LL 仍有原单或凭据更新待核对，不能更换地址或密钥")
			}
		}
		if time.Now().Before(state.LL.RetryAt) {
			return invalidManualRefill("LL 正在退避，请稍后重试")
		}
		cipher, err := s.encryptor.Encrypt(token)
		if err != nil {
			return errors.New("LL 密钥加密失败")
		}
		// Validate using a temporary connection; only a successful read commits it.
		candidate := state
		candidate.LL.BaseURL, candidate.LL.TokenHash = base, hash
		p := s.llClient(&candidate, func() error { state.LL.Requests = candidate.LL.Requests; return saveRefillState(&state, save) })
		products, wallet, err := p.Catalog(ctx, token)
		if err != nil {
			var storage *llRequestReservationError
			if errors.As(err, &storage) {
				return err
			}
			if base == state.LL.BaseURL && hash == state.LL.TokenHash {
				state.LL.RetryAt = time.Now().Add(refillRetryDelay(err, 1))
				if e := saveRefillState(&state, save); e != nil {
					return e
				}
			}
			return invalidManualRefill("无法读取 LL 商品和余额：" + err.Error())
		}
		now := time.Now()
		candidate.LL.EncryptedToken, candidate.LL.FundingMode = cipher, mode
		candidate.LL.Products, candidate.LL.Wallet, candidate.LL.CheckedAt = products, wallet, &now
		candidate.Revision++
		return saveRefillState(&candidate, save)
	})
}

func (s *AccountRefillService) CatalogLL(ctx context.Context) (LLRefillView, error) {
	var result LLRefillView
	err := withAccountRefillConfigLock(ctx, s.store, 60*time.Second, func(raw string, save func(string) error) error {
		state, err := decodeAccountRefillState(raw)
		if err != nil {
			return err
		}
		if err := s.refreshLL(ctx, &state, func() error { return saveRefillState(&state, save) }); err != nil {
			return err
		}
		result = state.viewLL()
		return nil
	})
	return result, err
}

func (s *AccountRefillService) refreshLL(ctx context.Context, state *accountRefillState, persist func() error) error {
	if time.Now().Before(state.LL.RetryAt) || time.Now().Before(state.LL.CatalogRetryAt) {
		return invalidManualRefill("LL 正在退避，请稍后重试")
	}
	token, err := s.encryptor.Decrypt(state.LL.EncryptedToken)
	if err != nil || token == "" || state.LL.BaseURL == "" {
		return invalidManualRefill("请先配置 LL 商城地址与客户密钥")
	}
	products, wallet, err := s.llClient(state, persist).Catalog(ctx, token)
	if err != nil {
		var storage *llRequestReservationError
		if errors.As(err, &storage) {
			return err
		}
		var remote *refillProviderError
		if errors.As(err, &remote) && (remote.code == 401 || remote.code == 403 || remote.code == 429) {
			state.LL.RetryAt = time.Now().Add(refillRetryDelay(err, 1))
		}
		state.LL.CatalogRetryAt = time.Now().Add(refillRetryDelay(err, 1))
		if e := persist(); e != nil {
			return e
		}
		return invalidManualRefill(err.Error())
	}
	now := time.Now()
	state.LL.Products, state.LL.Wallet, state.LL.CheckedAt = products, wallet, &now
	state.LL.CatalogRetryAt = time.Time{}
	return persist()
}

func (s *AccountRefillService) llPurchaseQuote(ctx context.Context, state *accountRefillState, plans []string, persist func() error) ([]RefillQuote, error) {
	if err := s.refreshLL(ctx, state, persist); err != nil {
		return nil, err
	}
	quotes := make([]RefillQuote, 0, len(plans))
	var total int64
	required := map[string]int{}
	for _, plan := range plans {
		var product *LLProduct
		for i := range state.LL.Products {
			if state.LL.Products[i].ID == plan {
				product = &state.LL.Products[i]
				break
			}
		}
		if product == nil || !product.available() {
			return nil, refillStockUnavailable("LL 所选商品不可用或缺货")
		}
		limits := state.Config.limitsLL()
		if product.PriceCents > limits.MaxUnitPriceCents || limits.DailyMaxCents <= 0 {
			return nil, invalidManualRefill("LL 商品单价超过上限或尚未配置人民币预算")
		}
		required[plan]++
		if product.Stock != nil && product.DeliveryMode != "reserve" && required[plan] > *product.Stock {
			return nil, refillStockUnavailable("LL 库存不足以创建整批任务")
		}
		total += product.PriceCents
		quotes = append(quotes, RefillQuote{Service: "refill", Plan: plan, Label: product.Title, Price: float64(product.PriceCents) / 100, PriceVersion: product.PriceCents, Enabled: true, Terms: product.AftersaleTerms})
	}
	var held int64
	add := func(other accountRefillState) {
		// The API does not identify the actual payer. Conservatively share holds
		// across the same marketplace, including different keys/shared wallets.
		if other.LL.BaseURL != state.LL.BaseURL {
			return
		}
		for _, j := range other.Jobs {
			if j.Provider == refillProviderLL && j.pending() && j.SupplierID == "" && j.LLOrder != nil {
				held += j.LLOrder.ExpectedPriceCents
			}
		}
	}
	add(*state)
	if stores, ok := s.rootService().store.(AccountRefillGroupStore); ok {
		rows, err := stores.ListRules(ctx)
		if err != nil {
			return nil, err
		}
		for id, raw := range rows {
			if id == s.ruleGroupID {
				continue
			}
			other, err := decodeAccountRefillState(raw)
			if err != nil {
				return nil, err
			}
			add(other)
		}
	}
	if state.LL.Wallet == nil {
		return nil, invalidManualRefill("LL 可用余额未知")
	}
	// auto cannot mix self and shared funds for one order. This conservative
	// batch check reserves from one funding source and never promises a split.
	available := state.LL.Wallet.available(state.LL.FundingMode)
	if available < total {
		return nil, supplyUnavailable("LL 余额或代付额度不足")
	}
	if available < total+held {
		return nil, invalidManualRefill("LL 余额不足（含各分组未确认订单预占）")
	}
	day := time.Now().In(refillTimezone).Format("2006-01-02")
	if state.LL.Usage[day]+total > state.Config.limitsLL().DailyMaxCents {
		return nil, invalidManualRefill("LL 每日人民币预算不足")
	}
	return quotes, nil
}

func stampLLJob(j *AccountRefillJob, state *accountRefillState) {
	if j.Provider != refillProviderLL {
		return
	}
	j.LLOrder = &llOrderPayload{ProductID: j.Plan, ExpectedPriceCents: j.PriceVersion, Quantity: 1, DeliveryChoice: "download", FundingMode: state.LL.FundingMode, BuyerNote: "king-refill-" + j.ID}
	if j.LLOrder.FundingMode == "" {
		j.LLOrder.FundingMode = "auto"
	}
}

func llCents(price float64) int64 { return int64(math.Round(price * 100)) }
func (state *accountRefillState) releaseLLBudget(j *AccountRefillJob) {
	if j.BudgetReleased || j.LLOrder == nil {
		return
	}
	day := j.CreatedAt.In(refillTimezone).Format("2006-01-02")
	if state.LL.Usage == nil {
		state.LL.Usage = map[string]int64{}
	}
	state.LL.Usage[day] = refillMax(int64(0), state.LL.Usage[day]-j.LLOrder.ExpectedPriceCents)
	j.BudgetReleased = true
}

func (j AccountRefillJob) needsLLSync(now time.Time) bool {
	return j.Provider == refillProviderLL && j.Status == "imported" && j.AccountID > 0 && !j.CredentialsSyncStopped &&
		((j.SupplierExpiresAt != nil && !refillDeliveryExpired(j.SupplierExpiresAt, now)) ||
			(j.SupplierExpiresAt == nil && j.LLReceiptExpiresAt != nil && !refillDeliveryExpired(j.LLReceiptExpiresAt, now)))
}
