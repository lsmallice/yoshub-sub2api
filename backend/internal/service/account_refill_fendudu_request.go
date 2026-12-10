package service

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Persist this entire payload before the first POST. Protocol additions must
// never change the parameters of a purchase that has already been submitted.
type fenduduOrderPayload struct {
	Product              string `json:"product"`
	Count                int    `json:"count"`
	RequestID            string `json:"request_id"`
	DeliveryMode         string `json:"delivery_mode"`
	ConnectionID         string `json:"sub2api_config_id"`
	GroupIDs             string `json:"sub2api_group_ids"`
	PriorityMode         string `json:"priority_mode"`
	PriorityValue        int    `json:"priority_value"`
	WSMode               string `json:"sub2api_ws_mode"`
	ProxyMode            string `json:"push_proxy_mode"`
	ProxyRef             string `json:"push_proxy_ref"`
	SubscriptionSchedule int    `json:"subscription_schedule"`
	AutoReorder          int    `json:"auto_reorder"`
	HealReorder          int    `json:"heal_reorder"`
	FallbackConnectionID string `json:"push_fallback_config_id"`
}

func buildFenduduOrderPayload(j AccountRefillJob) (*fenduduOrderPayload, error) {
	if !validFenduduPlan(j.Plan) || !validFenduduIdentifier(j.FenduduConnectionID, true) || len(j.ID) < 16 || !validFenduduIdentifier(j.ID, false) {
		return nil, errors.New("粉嘟嘟商品、连接或请求编号无效，未发送下单请求")
	}
	mode := j.DeliveryConfig.WSMode
	if mode == "" {
		mode = "off"
	}
	switch mode {
	case "off", "ctx_pool", "passthrough", "http_bridge":
	default:
		return nil, errors.New("粉嘟嘟 WS 模式无效，未发送下单请求")
	}
	if j.DeliveryConfig.Priority < 0 || j.DeliveryConfig.Priority > 1000 {
		return nil, errors.New("粉嘟嘟固定优先级须为 0–1000，未发送下单请求")
	}
	groups := make([]string, len(j.DeliveryGroupIDs))
	for i, id := range j.DeliveryGroupIDs {
		if id <= 0 {
			return nil, errors.New("粉嘟嘟推送分组无效，未发送下单请求")
		}
		groups[i] = strconv.FormatInt(id, 10)
	}
	payload := &fenduduOrderPayload{Product: j.Plan, Count: 1, RequestID: j.ID, DeliveryMode: "push",
		ConnectionID: j.FenduduConnectionID, GroupIDs: strings.Join(groups, ","),
		PriorityMode: "fixed", PriorityValue: j.DeliveryConfig.Priority, WSMode: mode}
	// Native IPv6 and random assignment belong to local adoption. Only a fixed,
	// already selected proxy can be sent to the supplier without allocating twice.
	if j.DeliveryConfig.ProxyMode == "specified" && j.DeliveryConfig.ProxyID != nil && *j.DeliveryConfig.ProxyID > 0 {
		payload.ProxyMode, payload.ProxyRef = "sub2", strconv.FormatInt(*j.DeliveryConfig.ProxyID, 10)
	}
	return payload, nil
}

type fenduduOrderRequest struct {
	Success     bool          `json:"success"`
	Found       *bool         `json:"found"`
	RequestID   string        `json:"request_id"`
	State       string        `json:"state"`
	Pending     bool          `json:"pending"`
	CycleIDs    []string      `json:"cycle_ids"`
	OrderResult *fenduduOrder `json:"order_result"`
	Error       string        `json:"error"`
}

type fenduduRequestReader interface {
	OrderRequest(context.Context, string, string) (*fenduduOrderRequest, error)
}

type fenduduRequestRejectedError struct{ message string }

func (e *fenduduRequestRejectedError) Error() string { return e.message }

func (p *httpFenduduProvider) OrderRequest(ctx context.Context, token, id string) (*fenduduOrderRequest, error) {
	if len(id) < 16 || !validFenduduIdentifier(id, false) {
		return nil, errors.New("粉嘟嘟原请求编号无效")
	}
	var out fenduduOrderRequest
	if err := p.request(ctx, token, http.MethodGet, "/order-request?request_id="+url.QueryEscape(id), nil, &out); err != nil {
		return nil, err
	}
	out.Error = fenduduPublicMessage(out.Error, token)
	if out.OrderResult != nil {
		out.OrderResult.Error = fenduduPublicMessage(out.OrderResult.Error, token)
		out.OrderResult.Warning = fenduduPublicMessage(out.OrderResult.Warning, token)
	}
	if !out.Success || out.Found == nil || out.RequestID != "" && out.RequestID != id {
		if out.Error != "" {
			return nil, errors.New(out.Error)
		}
		return nil, errors.New("粉嘟嘟原请求查询返回不完整，继续保留原任务")
	}
	return &out, nil
}

func (s *AccountRefillService) recoverFenduduRequest(ctx context.Context, reader fenduduRequestReader, token string, state *accountRefillState, j AccountRefillJob) (*fenduduCycle, error) {
	result, err := reader.OrderRequest(ctx, token, j.ID)
	if err != nil {
		return nil, err
	}
	if result == nil || !result.Success || result.Found == nil || !*result.Found {
		return nil, errors.New("粉嘟嘟暂未查到原请求，继续按原编号核对；不会重新购买")
	}
	switch result.State {
	case "processing", "completed", "needs_reconciliation":
	default:
		return nil, errors.New("粉嘟嘟原请求状态不明确，继续核对")
	}
	ids := result.CycleIDs
	if result.State == "completed" && !result.Pending && len(ids) == 0 && result.OrderResult.rejected() {
		return nil, &fenduduRequestRejectedError{result.OrderResult.Error}
	}
	if len(ids) != 1 || !validFenduduIdentifier(ids[0], false) {
		return nil, errors.New("粉嘟嘟原请求尚未返回唯一订单，继续自动查询；不会重新购买")
	}
	if result.OrderResult != nil {
		for _, id := range result.OrderResult.CycleIDs {
			if id != ids[0] {
				return nil, errors.New("粉嘟嘟原请求回执的订单编号不一致，保留待核对")
			}
		}
	}
	if err := s.fenduduOrderUnclaimed(ctx, state.Jobs, j.ID, ids[0]); err != nil {
		return nil, err
	}
	cycle, err := s.fenduduClient().Cycle(ctx, token, ids[0])
	if err != nil {
		return nil, err
	}
	j.SupplierID, j.FenduduRequestVerified = ids[0], true
	if err := validateFenduduCycle(cycle, j); err != nil {
		return nil, err
	}
	// Exact request ownership permits binding before push/authorization completes.
	cycle.requestMatched = true
	return cycle, nil
}
