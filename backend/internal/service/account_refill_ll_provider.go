package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	refillProviderLL = "ll"
	defaultLLBaseURL = "https://shop.laoliimage2.win/api/customer/v1"
)

type LLProduct struct {
	ID             string `json:"id"`
	Title          string `json:"title"`
	PriceCents     int64  `json:"price_cents"`
	Stock          *int   `json:"stock,omitempty"`
	CanPurchase    *bool  `json:"can_purchase,omitempty"`
	DeliveryMode   string `json:"delivery_mode,omitempty"`
	Status         string `json:"status,omitempty"`
	Type           string `json:"type,omitempty"`
	Expired        bool   `json:"expired,omitempty"`
	Closed         bool   `json:"closed,omitempty"`
	AftersaleTerms string `json:"aftersale_terms,omitempty"`
}

func (p LLProduct) available() bool {
	return p.PriceCents > 0 && !p.Expired && !p.Closed && (p.CanPurchase == nil || *p.CanPurchase) &&
		(p.Stock == nil || *p.Stock > 0 || p.DeliveryMode == "reserve") &&
		(p.Status == "" || p.Status == "active" || p.Status == "available") &&
		(p.Type == "" || p.Type == "account")
}

type LLWallet struct {
	AvailableCents             int64 `json:"available_cents"`
	SharedCreditAvailableCents int64 `json:"shared_credit_available_cents"`
	PurchasingPowerCents       int64 `json:"purchasing_power_cents"`
}

func (w LLWallet) available(mode string) int64 {
	switch mode {
	case "self":
		return w.AvailableCents
	case "shared":
		return w.SharedCreditAvailableCents
	default:
		return refillMax(w.AvailableCents, w.SharedCreditAvailableCents)
	}
}

type llOrderPayload struct {
	ProductID          string `json:"product_id"`
	ExpectedPriceCents int64  `json:"expected_price_cents"`
	Quantity           int    `json:"quantity"`
	DeliveryChoice     string `json:"delivery_choice"`
	AllowReservation   bool   `json:"allow_reservation"`
	FundingMode        string `json:"funding_mode"`
	BuyerNote          string `json:"buyer_note"`
}

type llAccountStatus struct {
	CanDownloadJSON bool   `json:"can_download_json"`
	Generation      int64  `json:"generation"`
	Status          string `json:"status"`
}

type llTiming struct {
	LimitedAccount  *bool  `json:"limited_account"`
	ExpiresAt       *int64 `json:"expires_at"`
	EstimatedUntil  *int64 `json:"estimated_until"`
	ValidityMinutes int64  `json:"validity_minutes"`
	ReceiptSource   string `json:"receipt_source"`
	Receipt         struct {
		StartedAt      int64 `json:"started_at"`
		EstimatedUntil int64 `json:"estimated_until"`
	} `json:"receipt"`
}

type llOrder struct {
	ID             string          `json:"id"`
	ProductID      string          `json:"product_id"`
	Quantity       int             `json:"quantity"`
	AmountCents    int64           `json:"amount_cents"`
	Status         string          `json:"status"`
	DeliveryChoice string          `json:"delivery_choice"`
	AccountStatus  llAccountStatus `json:"account_status"`
	Timing         llTiming        `json:"timing"`
}

func (o *llOrder) lease() *int64 {
	// estimated_until is a display estimate, never a supplier lease.
	if o != nil && o.Timing.LimitedAccount != nil && *o.Timing.LimitedAccount && o.Timing.ExpiresAt != nil && *o.Timing.ExpiresAt > 0 && *o.Timing.ExpiresAt <= 253402214399 {
		return o.Timing.ExpiresAt
	}
	return nil
}

func (o *llOrder) nonLimited() bool {
	return o != nil && o.Timing.LimitedAccount != nil && !*o.Timing.LimitedAccount && o.Timing.ExpiresAt == nil
}

func (o *llOrder) receiptEstimate() *int64 {
	if !o.nonLimited() || (o.Timing.ReceiptSource != "download" && o.Timing.ReceiptSource != "sub2_import") {
		return nil
	}
	r := o.Timing.Receipt
	if o.Timing.ValidityMinutes < 1 || o.Timing.ValidityMinutes > 525600 ||
		r.StartedAt <= 0 || r.EstimatedUntil <= r.StartedAt || r.EstimatedUntil > 253402214399 ||
		r.EstimatedUntil-r.StartedAt != o.Timing.ValidityMinutes*60 {
		return nil
	}
	return &r.EstimatedUntil
}

func validateLLOrder(o *llOrder, j AccountRefillJob) error {
	if o == nil || !validLLID(o.ID) || j.LLOrder == nil || (j.SupplierID != "" && o.ID != j.SupplierID) ||
		o.ProductID != j.LLOrder.ProductID || o.Quantity != 1 || o.AmountCents != j.LLOrder.ExpectedPriceCents ||
		o.DeliveryChoice != "download" || o.Status == "" || len(o.Status) > 128 || o.AccountStatus.Generation < 0 {
		return errors.New("LL 订单与原采购参数不匹配，保留原单核对")
	}
	return nil
}

type llProvider interface {
	Catalog(context.Context, string) ([]LLProduct, *LLWallet, error)
	Submit(context.Context, string, AccountRefillJob) (*llOrder, error)
	Status(context.Context, string, string) (*llOrder, error)
	Delivery(context.Context, string, string) (*RefillDelivery, error)
}

type llAPIError struct {
	remote *refillProviderError
	code   string
}

func (e *llAPIError) Unwrap() error { return e.remote }
func (e *llAPIError) Error() string {
	message := map[string]string{
		"INSUFFICIENT_BALANCE":          "可用余额或代付额度不足",
		"PRICE_CHANGED_CONFIRM":         "商品价格已变化，请刷新报价后重新确认",
		"OUT_OF_STOCK":                  "商品库存不足",
		"IDEMPOTENCY_KEY_REUSED":        "原采购键参数冲突，需核对原单",
		"CUSTOMER_ORDER_REMOVED":        "原订单已被移除，需核对扣款结果",
		"CUSTOMER_API_AUTH_REQUIRED":    "客户密钥无效或已过期",
		"CUSTOMER_API_SCOPE_REQUIRED":   "客户密钥权限不足",
		"SUB2_JSON_NOT_READY":           "账号 JSON 尚未就绪",
		"CUSTOMER_ORDER_FIELDS_INVALID": "订单参数被拒绝",
	}[e.code]
	if message == "" {
		message = "请求未完成，保留原单核对"
	}
	return fmt.Sprintf("LL %s（HTTP %d）", message, e.remote.code)
}

func (e *llAPIError) rejectedPurchase() bool {
	// A lost response, auth failure after key rotation, and unknown conflict do
	// not prove the original POST was rejected. Only documented atomic refusals.
	return e.remote.code == 402 && e.code == "INSUFFICIENT_BALANCE" ||
		e.remote.code == 409 && (e.code == "PRICE_CHANGED_CONFIRM" || e.code == "OUT_OF_STOCK") ||
		e.remote.code == 422 && e.code == "CUSTOMER_ORDER_FIELDS_INVALID"
}

type httpLLProvider struct {
	base          string
	client        *http.Client
	beforeRequest func(context.Context) error
}

var llHTTPTransport = func() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = safeDialContext
	return transport
}()

func newHTTPLLProvider(base string) *httpLLProvider {
	return &httpLLProvider{base: base, client: &http.Client{Transport: llHTTPTransport, Timeout: 25 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func normalizeLLBaseURL(value string) (string, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(value), "/"))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || len(value) > 2048 {
		return "", errors.New("LL 地址须为 HTTPS 商城地址，不含密钥、查询参数或片段")
	}
	if u.Path == "" {
		u.Path = "/api/customer/v1"
	}
	u.Host = strings.ToLower(u.Host)
	if u.Port() == "443" {
		u.Host = u.Hostname()
		if strings.Contains(u.Host, ":") {
			u.Host = "[" + u.Host + "]"
		}
	}
	if isBlockedHostname(u.Hostname()) || net.ParseIP(u.Hostname()) != nil && isPrivateIP(net.ParseIP(u.Hostname())) {
		return "", errors.New("LL 地址必须指向公网商城")
	}
	if u.Path != "/api/customer/v1" {
		return "", errors.New("LL 地址须为商城根地址或 /api/customer/v1")
	}
	return u.String(), nil
}

func validLLID(value string) bool {
	return validRefillPlanID(value) && !strings.HasPrefix(strings.ToLower(value), "mk_")
}
func validLLToken(value string) bool {
	return strings.HasPrefix(value, "mk_") && valid558669Token(value)
}

func (p *httpLLProvider) request(ctx context.Context, token, method, path, key string, body, out any) error {
	var raw []byte
	var err error
	if body != nil {
		raw, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, p.base+path, bytes.NewReader(raw))
	if err != nil {
		return errors.New("LL 请求构建失败")
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if p.beforeRequest != nil {
		if err := p.beforeRequest(ctx); err != nil {
			return err
		}
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return &refillProviderTemporaryError{"LL 连接中断，保留原采购键重试"}
	}
	defer resp.Body.Close()
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024+1))
	complete := readErr == nil && len(data) <= 2*1024*1024
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		delay := 20 * time.Second
		if n, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && n > 0 {
			delay = time.Duration(min(n, 86400)) * time.Second
		} else if at, err := http.ParseTime(resp.Header.Get("Retry-After")); err == nil {
			delay = refillMax(delay, refillMin(time.Until(at), 24*time.Hour))
		}
		failure := &llAPIError{remote: &refillProviderError{code: resp.StatusCode, retryAfter: delay}}
		var envelope struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if complete && json.Unmarshal(data, &envelope) == nil {
			failure.code = envelope.Error.Code
		}
		return failure
	}
	if !complete || json.Unmarshal(data, out) != nil {
		return &refillProviderTemporaryError{"LL 响应不完整，保留原采购键重试"}
	}
	return nil
}

func (p *httpLLProvider) Catalog(ctx context.Context, token string) ([]LLProduct, *LLWallet, error) {
	var wallet struct {
		Available *int64 `json:"available_cents"`
		Shared    *int64 `json:"shared_credit_available_cents"`
		Power     *int64 `json:"purchasing_power_cents"`
	}
	if err := p.request(ctx, token, http.MethodGet, "/wallet", "", nil, &wallet); err != nil {
		return nil, nil, err
	}
	if wallet.Available == nil || wallet.Shared == nil || wallet.Power == nil || *wallet.Available < 0 || *wallet.Shared < 0 || *wallet.Power < 0 || *wallet.Power > 1e12 || *wallet.Available > *wallet.Power || *wallet.Shared > *wallet.Power || *wallet.Available+*wallet.Shared != *wallet.Power {
		return nil, nil, errors.New("LL 钱包响应缺少有效的人民币分金额")
	}
	products := []LLProduct{}
	seen := map[string]bool{}
	for page := 1; page <= 20; page++ {
		var raw json.RawMessage
		if err := p.request(ctx, token, http.MethodGet, fmt.Sprintf("/products?page=%d&page_size=100", page), "", nil, &raw); err != nil {
			return nil, nil, err
		}
		var result struct {
			Items    []LLProduct `json:"items"`
			Products []LLProduct `json:"products"`
			Total    *int        `json:"total"`
		}
		if json.Unmarshal(raw, &result) != nil {
			return nil, nil, errors.New("LL 商品列表响应无效")
		}
		if result.Total != nil && (*result.Total < 0 || *result.Total > 2000) {
			return nil, nil, errors.New("LL 商品分页总数无效或超过上限")
		}
		items := result.Items
		if items == nil {
			items = result.Products
		}
		if items == nil || len(items) > 100 {
			return nil, nil, errors.New("LL 商品列表缺少 items/products 数组")
		}
		for _, item := range items {
			if !validLLID(item.ID) || seen[item.ID] || item.PriceCents <= 0 || item.PriceCents > 1e9 || len(item.Title) > 1024 || len(item.AftersaleTerms) > 4000 {
				return nil, nil, errors.New("LL 商品编号、价格或分页结果无效")
			}
			seen[item.ID] = true
			// Supplier text is displayed, but a reflected credential is never kept.
			item.Title = strings.ReplaceAll(item.Title, token, "[REDACTED]")
			item.AftersaleTerms = strings.ReplaceAll(item.AftersaleTerms, token, "[REDACTED]")
			item.Status = strings.ReplaceAll(item.Status, token, "[REDACTED]")
			item.Type = strings.ReplaceAll(item.Type, token, "[REDACTED]")
			item.DeliveryMode = strings.ReplaceAll(item.DeliveryMode, token, "[REDACTED]")
			products = append(products, item)
		}
		if result.Total != nil && len(products) > *result.Total {
			return nil, nil, errors.New("LL 商品分页总数不一致")
		}
		if result.Total != nil && len(products) == *result.Total || result.Total == nil && len(items) < 100 {
			return products, &LLWallet{*wallet.Available, *wallet.Shared, *wallet.Power}, nil
		}
		if len(items) == 0 {
			break
		}
	}
	return nil, nil, errors.New("LL 商品分页未完整返回，未更新目录")
}

func (p *httpLLProvider) Submit(ctx context.Context, token string, j AccountRefillJob) (*llOrder, error) {
	b := j.LLOrder
	if b == nil || b.ProductID != j.Plan || b.ExpectedPriceCents <= 0 || b.ExpectedPriceCents != j.PriceVersion || b.Quantity != 1 || b.DeliveryChoice != "download" || b.BuyerNote != "king-refill-"+j.ID || b.AllowReservation || !validLLFunding(b.FundingMode) {
		return nil, errors.New("LL 原采购快照无效，未发送下单请求")
	}
	var result struct {
		RequestID  string    `json:"request_id"`
		Quantity   int       `json:"quantity"`
		TotalCents int64     `json:"total_cents"`
		Orders     []llOrder `json:"orders"`
	}
	if err := p.request(ctx, token, http.MethodPost, "/orders", "king-refill-"+j.ID, b, &result); err != nil {
		return nil, err
	}
	if result.RequestID == "" || result.Quantity != 1 || result.TotalCents != b.ExpectedPriceCents || len(result.Orders) != 1 {
		return nil, &refillProviderTemporaryError{"LL 下单回执不完整，使用原采购键核对"}
	}
	return &result.Orders[0], nil
}

func (p *httpLLProvider) Status(ctx context.Context, token, id string) (*llOrder, error) {
	if !validLLID(id) {
		return nil, errors.New("LL 订单编号无效")
	}
	var order llOrder
	if err := p.request(ctx, token, http.MethodGet, "/orders/"+url.PathEscape(id), "", nil, &order); err != nil {
		return nil, err
	}
	return &order, nil
}

func (p *httpLLProvider) Delivery(ctx context.Context, token, id string) (*RefillDelivery, error) {
	if !validLLID(id) {
		return nil, errors.New("LL 订单编号无效")
	}
	var delivery RefillDelivery
	if err := p.request(ctx, token, http.MethodGet, "/orders/"+url.PathEscape(id)+"/json?kind=sub2", "", nil, &delivery); err != nil {
		return nil, err
	}
	return &delivery, nil
}
