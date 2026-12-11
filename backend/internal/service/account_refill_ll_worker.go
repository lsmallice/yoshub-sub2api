package service

import (
	"context"
	"errors"
	"time"
)

func (s *AccountRefillService) advanceLLJobs(ctx context.Context, state *accountRefillState, now time.Time, persist func() error) error {
	if state.LL.EncryptedToken == "" || now.Before(state.LL.RetryAt) {
		return nil
	}
	index := -1
	for i, j := range state.Jobs {
		if j.Provider != refillProviderLL || now.Before(j.NextAttemptAt) || (!j.pending() && !j.needsLLSync(now)) || j.Status == "blocked" || (!state.Config.PushEnabled && j.Status == "awaiting_push") {
			continue
		}
		if index < 0 || j.NextAttemptAt.Before(state.Jobs[index].NextAttemptAt) {
			index = i
		}
	}
	if index < 0 {
		return nil
	}
	return s.advanceLL(ctx, state, &state.Jobs[index], persist)
}

func (s *AccountRefillService) failLL(state *accountRefillState, j *AccountRefillJob, err error, persist func() error) error {
	var storage *llRequestReservationError
	if errors.As(err, &storage) {
		return err
	}
	j.Error = "LL 原单暂未完成，保留原采购键和预算继续核对"
	j.NextAttemptAt = nextRefillOrderPoll(err)
	var remote *refillProviderError
	if errors.As(err, &remote) {
		if remote.code == 429 || remote.code == 401 || remote.code == 403 {
			state.LL.RetryAt = time.Now().Add(refillRetryDelay(err, 1))
			j.NextAttemptAt = state.LL.RetryAt
		}
		if remote.code >= 400 && remote.code < 500 && remote.code != 429 && remote.code != 409 && j.Status != "imported" {
			j.Status = "blocked"
		}
	}
	var api *llAPIError
	if errors.As(err, &api) {
		j.Error = api.Error()
	}
	state.Message = j.Error
	return persist()
}

func (s *AccountRefillService) advanceLL(ctx context.Context, state *accountRefillState, j *AccountRefillJob, persist func() error) error {
	if time.Now().Before(state.LL.RetryAt) {
		return nil
	}
	if j.LLOrder == nil {
		j.Status, j.Error = "blocked", "LL 原采购快照缺失，未发起购买"
		return persist()
	}
	token, err := s.encryptor.Decrypt(state.LL.EncryptedToken)
	if err != nil || token == "" {
		return errors.New("LL 客户密钥不可用")
	}
	if err := s.notifyRefillStarted(ctx, state, j, persist); err != nil {
		return err
	}
	client := s.llClient(state, persist)
	now := time.Now()
	j.UpdatedAt = now
	imported := j.Status == "imported"
	var order *llOrder
	if j.SupplierID == "" {
		if j.SubmissionStartedAt == nil {
			j.SubmissionStartedAt = &now
			if err := persist(); err != nil {
				return err
			}
		}
		order, err = client.Submit(ctx, token, *j)
	} else {
		order, err = client.Status(ctx, token, j.SupplierID)
	}
	j.Attempts++
	if err != nil {
		var api *llAPIError
		if j.SupplierID == "" && errors.As(err, &api) && api.rejectedPurchase() {
			j.Status, j.SupplierStatus, j.Error, j.FinishedAt = "failed", "rejected", api.Error(), &now
			j.BillingStatus = "not_charged"
			state.releaseLLBudget(j)
			if err := s.confirmRefillFailure(ctx, state, j); err != nil {
				return err
			}
			if err := s.notifyRefillFailed(ctx, state, j, persist); err != nil {
				return err
			}
			return persist()
		}
		return s.failLL(state, j, err, persist)
	}
	if err := validateLLOrder(order, *j); err != nil {
		// Do not adopt an unrelated ID from a malformed receipt. Replaying the
		// exact saved POST can only retrieve this purchase's original receipt.
		if !imported {
			j.Status = "supplier_unknown"
		}
		j.Error, j.NextAttemptAt = err.Error(), nextRefillOrderPoll(nil)
		return persist()
	}
	if j.SupplierID == "" {
		if err := s.llOrderUnclaimed(ctx, state, j.ID, order.ID); err != nil {
			j.Status, j.Error, j.NextAttemptAt = "supplier_unknown", "LL 返回的订单已关联其他任务，保留采购键核对", nextRefillOrderPoll(nil)
			return persist()
		}
	}
	j.SupplierID, j.SupplierStatus, j.BillingStatus = order.ID, order.Status, "consumed"
	j.ResultReady = order.AccountStatus.CanDownloadJSON
	j.DeliveryVersion = order.AccountStatus.Generation
	j.Error = ""
	j.NextAttemptAt = nextRefillOrderPoll(nil)
	if expires := order.lease(); expires != nil {
		j.SupplierExpiresAt = expires
		if !imported && (j.ExpiresAt == nil || *expires < *j.ExpiresAt) {
			j.ExpiresAt = expires
		}
	}
	if imported {
		j.NextAttemptAt = now.Add(5 * time.Minute)
		if order.Status == "completed" && j.ResultReady && j.DeliveryVersion > j.AppliedDeliveryVersion {
			delivery, err := client.Delivery(ctx, token, j.SupplierID)
			if err != nil {
				return s.failLL(state, j, err, persist)
			}
			current, err := client.Status(ctx, token, j.SupplierID)
			if err != nil {
				return s.failLL(state, j, err, persist)
			}
			if err := validateLLOrder(current, *j); err != nil || current.Status != "completed" || !current.AccountStatus.CanDownloadJSON || current.AccountStatus.Generation != j.DeliveryVersion {
				j.Error = "LL 下载期间凭据版本发生变化，保留原账号并重新核对"
				return persist()
			}
			syncer, ok := s.admin.(interface {
				SyncLLDelivery(context.Context, AccountRefillJob, *RefillDelivery) error
			})
			if !ok {
				j.Error = "LL 凭据同步服务不可用"
				return persist()
			}
			if err := syncer.SyncLLDelivery(ctx, *j, delivery); err != nil {
				j.Error = "LL 凭据身份核对失败，保留原账号"
			} else {
				j.AppliedDeliveryVersion = j.DeliveryVersion
			}
		}
		return persist()
	}
	switch order.Status {
	case "awaiting_seller", "pending", "processing":
		j.Status = "processing"
	case "completed":
		j.Status = "awaiting_delivery"
	default:
		j.Status = "supplier_unknown"
		j.Error = "LL 订单状态待核对，未按失败重购或释放预算"
	}
	if err := persist(); err != nil {
		return err
	}
	if order.Status != "completed" || !j.ResultReady {
		return nil
	}
	if !state.Config.PushEnabled {
		j.Status = "awaiting_push"
		return persist()
	}
	j.Status = "importing"
	if err := persist(); err != nil {
		return err
	}
	err = s.importDeliveryUsing(ctx, j, func() (*RefillDelivery, error) {
		delivery, err := client.Delivery(ctx, token, j.SupplierID)
		if err != nil {
			return nil, err
		}
		if err := validateRefillDelivery(delivery); err != nil {
			return nil, err
		}
		// First download may start the receipt clock. Confirm its fixed lease
		// or explicit receipt estimate instead of starting a new local timer.
		confirmed, err := client.Status(ctx, token, j.SupplierID)
		if err != nil {
			return nil, err
		}
		if err := validateLLOrder(confirmed, *j); err != nil {
			return nil, err
		}
		if confirmed.Status != "completed" || !confirmed.AccountStatus.CanDownloadJSON || confirmed.AccountStatus.Generation != order.AccountStatus.Generation {
			return nil, errors.New("LL 交付版本变化，请重新核对")
		}
		if expires := confirmed.lease(); expires != nil {
			j.SupplierExpiresAt = expires
		}
		if source := delivery.Accounts[0].ExpiresAt; source != nil && *source > 0 && *source <= 253402214399 &&
			(j.SupplierExpiresAt == nil || *source < *j.SupplierExpiresAt) {
			j.SupplierExpiresAt = source
		}
		if j.SupplierExpiresAt != nil {
			if j.ExpiresAt == nil || *j.SupplierExpiresAt < *j.ExpiresAt {
				j.ExpiresAt = j.SupplierExpiresAt
			}
		} else if estimate := confirmed.receiptEstimate(); estimate != nil {
			// Freeze the original receipt estimate, never now + validity or a
			// later generation's timer. It is not a confirmed supplier lease.
			if j.LLReceiptExpiresAt == nil || *estimate < *j.LLReceiptExpiresAt {
				j.LLReceiptExpiresAt = estimate
			}
			if j.ExpiresAt == nil || *j.LLReceiptExpiresAt < *j.ExpiresAt {
				j.ExpiresAt = j.LLReceiptExpiresAt
			}
		} else {
			return nil, errRefillMissingLease
		}
		if err := persist(); err != nil {
			return nil, &llRequestReservationError{cause: err}
		}
		if refillDeliveryExpired(j.ExpiresAt, time.Now()) {
			return nil, errRefillDeliveryExpired
		}
		return delivery, nil
	})
	if err != nil {
		var storage *llRequestReservationError
		if errors.As(err, &storage) {
			return err
		}
		j.Status = "import_failed"
		j.Error = llImportFailureMessage(err)
		if errors.Is(err, errRefillDeliveryExpired) {
			finishRefillDeliveryExpired(j, time.Now())
			return persist()
		}
		var remote *refillProviderError
		var temporary *refillProviderTemporaryError
		if errors.As(err, &remote) || errors.As(err, &temporary) {
			return s.failLL(state, j, err, persist)
		}
		j.NextAttemptAt = time.Now().Add(time.Minute)
		return persist()
	}
	now = time.Now()
	j.Status, j.Error, j.FinishedAt = "imported", "", &now
	j.NextAttemptAt = now.Add(5 * time.Minute)
	completeRefillExpiryDemand(state, *j)
	s.finishEmergencyDelivery(ctx, state, j)
	state.Message = "LL 账号已按本地推送设置导入"
	if err := s.notifyRefillImported(ctx, state, j, persist); err != nil {
		return err
	}
	return persist()
}

func llImportFailureMessage(err error) string {
	if errors.Is(err, errRefillMissingLease) {
		return "LL 未提供有效固定租期或已开始的收货倒计时；保留原单等待核对"
	}
	// Only known local validation messages are safe to return; upstream errors
	// can contain account credentials or arbitrary response bodies.
	switch err.Error() {
	case "号商交付不是有效的 SUB2API 账号 JSON", "号商交付缺少接入凭据", "交付缺少接入凭据",
		"指定截止时间已过期", "LL 交付版本变化，请重新核对", "发现重复导入标记，需要核对",
		"没有未达绑定上限的有效空闲代理，暂停新增补号", "事务代理分配服务不可用，请稍后重试":
		return "LL 本地导入失败：" + err.Error()
	default:
		return "LL 交付未完成本地导入，请核对账号和本地代理、推送设置；原订单已保留"
	}
}

func (s *adminServiceImpl) SyncLLDelivery(ctx context.Context, j AccountRefillJob, d *RefillDelivery) error {
	if j.Provider != refillProviderLL {
		return errors.New("LL 账号与原任务不匹配")
	}
	return s.syncVersionedRefillDelivery(ctx, j, d, "ll_api")
}

func (s *AccountRefillService) llOrderUnclaimed(ctx context.Context, state *accountRefillState, localID, supplierID string) error {
	check := func(other accountRefillState) error {
		if other.LL.BaseURL != state.LL.BaseURL {
			return nil
		}
		for _, job := range other.Jobs {
			if job.Provider == refillProviderLL && job.ID != localID && job.SupplierID == supplierID {
				return errors.New("LL 订单已关联其他任务")
			}
		}
		return nil
	}
	if err := check(*state); err != nil {
		return err
	}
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
			if err := check(other); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *AccountRefillService) downloadLL(ctx context.Context, id string) ([]byte, error) {
	var data []byte
	err := withAccountRefillConfigLock(ctx, s.store, 60*time.Second, func(raw string, save func(string) error) error {
		state, err := decodeAccountRefillState(raw)
		if err != nil {
			return err
		}
		for _, j := range state.Jobs {
			if j.ID != id || j.Provider != refillProviderLL {
				continue
			}
			// Delivery downloads can start the supplier's rental clock. Let the
			// worker own the first receipt and activation, then allow exports.
			if j.Status != "imported" || j.AccountID <= 0 {
				return refillDownloadError(409, "LL 尚未完成本地导入，请等待原单处理")
			}
			if refillDeliveryExpired(j.SupplierExpiresAt, time.Now()) {
				return refillDownloadError(410, "LL 订单租期已结束")
			}
			if time.Now().Before(state.LL.RetryAt) {
				return refillDownloadError(429, "LL 正在退避")
			}
			token, err := s.encryptor.Decrypt(state.LL.EncryptedToken)
			if err != nil {
				return errors.New("LL 密钥不可用")
			}
			persist := func() error { return saveRefillState(&state, save) }
			client := s.llClient(&state, persist)
			providerError := func(err error) error {
				var storage *llRequestReservationError
				if errors.As(err, &storage) {
					return err
				}
				var remote *refillProviderError
				if errors.As(err, &remote) && (remote.code == 429 || remote.code == 401 || remote.code == 403) {
					state.LL.RetryAt = time.Now().Add(refillRetryDelay(err, 1))
					if e := persist(); e != nil {
						return e
					}
				}
				return refillDownloadProviderError(err)
			}
			order, err := client.Status(ctx, token, j.SupplierID)
			if err == nil {
				err = validateLLOrder(order, j)
			}
			if err != nil {
				return providerError(err)
			}
			if order.Status != "completed" || !order.AccountStatus.CanDownloadJSON {
				return refillDownloadError(409, "LL 账号 JSON 尚未就绪")
			}
			if refillDeliveryExpired(order.lease(), time.Now()) {
				return refillDownloadError(410, "LL 订单租期已结束")
			}
			delivery, err := client.Delivery(ctx, token, j.SupplierID)
			if err != nil {
				return providerError(err)
			}
			if err := validateRefillDelivery(delivery); err != nil {
				return err
			}
			accounts, err := s.accounts.GetByIDs(ctx, []int64{j.AccountID})
			if err != nil || len(accounts) != 1 {
				return refillDownloadError(409, "LL 原账号不存在或暂无法核对")
			}
			if _, err := refreshedRefillCredentials(accounts[0], j, delivery, "ll_api"); err != nil {
				return refillDownloadError(409, "LL 交付身份与已导入账号不匹配")
			}
			if delivery.Proxies == nil {
				return refillDownloadError(502, "LL 交付缺少有效代理列表")
			}
			data, err = delivery.MarshalJSON()
			return err
		}
		return refillDownloadError(404, "当前分组没有此 LL 任务")
	})
	return data, err
}
