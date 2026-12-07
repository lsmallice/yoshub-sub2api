package service

import "time"

// OAuth accounts stay eligible after transient failures. Permanent credential
// errors, manual stops, expiry and provider quota limits have separate owners.
func (a *Account) AllowsTempUnschedulable() bool {
	return a != nil && a.Type != AccountTypeOAuth
}

func (a *Account) HasActiveTempUnschedulable(now time.Time) bool {
	return a.AllowsTempUnschedulable() && a.TempUnschedulableUntil != nil && now.Before(*a.TempUnschedulableUntil)
}
