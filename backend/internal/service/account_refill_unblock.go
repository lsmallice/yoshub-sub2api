package service

import (
	"context"
	"errors"
	"time"
)

// ReleaseScheduling changes only local demand accounting. The original order,
// supplier reservation and reconciliation schedule remain authoritative.
func (s *AccountRefillService) ReleaseScheduling(ctx context.Context, id string) error {
	return s.store.WithLock(ctx, func(raw string, save func(string) error) error {
		state, err := decodeAccountRefillState(raw)
		if err != nil {
			return err
		}
		for i := range state.Jobs {
			job := &state.Jobs[i]
			if job.ID != id {
				continue
			}
			if job.SchedulingReleasedAt != nil {
				return nil
			}
			if !job.pending() || job.AccountID != 0 || (job.Provider != "" && job.Provider != refillProviderMuze && job.Provider != refillProvider558669 && job.Provider != refillProviderLL && !job.activeFendudu()) ||
				(job.SupplierID == "" && job.SubmissionStartedAt == nil) {
				return errors.New("仅已提交且尚未导入的任务可以解除补号阻塞")
			}
			now := time.Now()
			job.SchedulingReleasedAt, job.UpdatedAt = &now, now
			if job.TimeoutIgnoredAt == nil {
				job.TimeoutIgnoredAt = &now
			}
			// Known supplier tasks can resume polling after a local import error.
			// Unknown submissions retain their original idempotency/recovery path.
			if job.SupplierID != "" && (job.Status == "blocked" || job.Status == "import_failed") {
				job.Status = "supplier_unknown"
			}
			state.NextCheckAt = time.Time{}
			state.Message = "已解除该任务的补号阻塞；原单继续核对，积分预占保留，后续按规则补号"
			return saveRefillState(&state, save)
		}
		return errors.New("任务不存在")
	})
}
