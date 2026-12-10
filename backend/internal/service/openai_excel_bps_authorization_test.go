package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

type excelBPSReceiptRepo struct {
	AccountRepository
	stored Account
}

func (r excelBPSReceiptRepo) FindByExtraField(_ context.Context, key string, value any) ([]Account, error) {
	if r.stored.Extra[key] == value {
		return []Account{r.stored}, nil
	}
	return nil, nil
}

func TestExcelBPSAuthorizationSavedMatchesWriteAndAccount(t *testing.T) {
	account := excelAccount()
	account.ID = 18
	account.Extra[excelBPSAuthorizationReceiptKey] = "new"
	account.Credentials[excelBPSAuthorizationReceiptKey] = "previous"
	check := func(receipt string, id int64, want bool) {
		t.Helper()
		svc := adminServiceImpl{accountRepo: excelBPSReceiptRepo{stored: *account}}
		saved, err := svc.ExcelBPSAuthorizationSaved(context.Background(), receipt, id)
		require.NoError(t, err)
		require.Equal(t, want, saved)
	}
	check("new", 18, false)
	account.Credentials[excelBPSAuthorizationReceiptKey] = "new"
	check("previous", 18, false)
	check("new", 0, true)
	check("new", 18, true)
	check("new", 19, false)
	account.Credentials["client_id"] = "another-client"
	check("new", 18, false)
}
