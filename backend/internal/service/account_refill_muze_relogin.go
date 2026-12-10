package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"
)

const muzeReloginMaxAttempts = 3

// Never turn slow login, a purchase failure or an ambiguous push failure into
// a relogin. Refunds and previously delivered accounts are also excluded.
func (c *muzeCycle) loginFailed() bool {
	if c == nil || !c.RechargeComplete || c.RefundPhase != "none" || c.Pushed || c.PushedAt != "" || c.PushStatus == "pushing" || c.PushStatus == "retrying" {
		return false
	}
	switch c.Status {
	case "loginFailed":
		return true
	case "done", "pushing":
		return c.PushStatus == "failed" && c.PushLoginFailed
	}
	return false
}

// The caller holds the shared refill lock and has just validated a fresh GET
// against this job. Persist the attempt before POST so restarts and instances
// share the same limit. Only subsequent GETs can confirm delivery or retry.
func (s *AccountRefillService) reloginMuzeFailure(ctx context.Context, token string, state *accountRefillState, j *AccountRefillJob, cycle *muzeCycle, persist func() error) (bool, error) {
	if j.Provider != refillProviderMuze || !j.pending() || j.AccountID != 0 || !cycle.loginFailed() || !state.Config.MonitorEnabled || !state.Config.PushEnabled {
		return false, nil
	}
	now := time.Now()
	if refillDeliveryExpired(cycle.expiresAt(), now) || refillDeliveryExpired(j.SupplierExpiresAt, now) ||
		(j.DeliveryConfig.ExpiryMode == "fixed" && refillDeliveryExpired(j.DeliveryConfig.FixedExpiresAt, now)) {
		return false, nil
	}
	j.Status = "processing"
	if j.MuzeReloginBlocked {
		j.Error = "Muze 登录失败，自动重登被号商拒绝；继续查询原订单，请核对号商权限或订单"
		return true, persist()
	}
	if j.MuzeReloginAttempts >= muzeReloginMaxAttempts {
		j.Error = "Muze 登录失败，已达到自动重登 3 次上限；继续查询原订单，沿用原超时流程"
		return true, persist()
	}
	interval := time.Duration(max(accountRefillMinIntervalSeconds, state.Config.CheckSeconds)) * time.Second
	if j.MuzeReloginLastAt != nil && now.Before(j.MuzeReloginLastAt.Add(interval)) {
		return true, persist()
	}
	provider, ok := s.muzeClient().(muzeReloginProvider)
	if !ok {
		return false, nil
	}
	j.MuzeReloginAttempts++
	j.MuzeReloginLastAt = &now
	j.Error = fmt.Sprintf("Muze 登录失败，正在自动重新登录并推送（%d/%d）", j.MuzeReloginAttempts, muzeReloginMaxAttempts)
	// If the process exits during POST, a replacement must first allow the
	// supplier request timeout to elapse and re-read the original order.
	j.NextAttemptAt = now.Add(refillMax(interval, 25*time.Second))
	if err := persist(); err != nil {
		return true, err
	}
	requestCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	err := provider.Relogin(requestCtx, token, j.SupplierID)
	cancel()
	j.NextAttemptAt = nextMuzeOrderPoll(state.Config, err)
	j.UpdatedAt = time.Now()
	j.SupplierError = ""
	if err == nil {
		j.Error = fmt.Sprintf("Muze 已受理自动重登（%d/%d），等待原订单推送", j.MuzeReloginAttempts, muzeReloginMaxAttempts)
	} else {
		j.Error = "Muze 自动重登结果待确认，等待下次查询原订单"
		var remote *refillProviderError
		if errors.As(err, &remote) {
			j.SupplierError = fmt.Sprintf("muze 重登 HTTP %d", remote.code)
			if remote.code == http.StatusTooManyRequests {
				state.Muze.RetryAt = j.NextAttemptAt
			}
			if remote.code >= 400 && remote.code < 500 && remote.code != http.StatusConflict && remote.code != http.StatusRequestTimeout && remote.code != http.StatusTooManyRequests {
				j.MuzeReloginBlocked = true
				j.Error = "Muze 自动重登被号商拒绝，继续查询原订单；请核对号商权限或订单"
			}
		}
	}
	return true, persist()
}
