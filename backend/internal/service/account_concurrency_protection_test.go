//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRiskConcurrencyProtectionSurvivesUnrelatedWrites(t *testing.T) {
	for _, tc := range []struct {
		name      string
		requested int
		explicit  bool
		want      int
		protected bool
	}{
		{"stale refresh", 100, false, 1, true},
		{"unchanged explicit", 1, true, 1, true},
		{"manual restore", 100, true, 100, false},
		{"manual unlimited", 0, true, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			if tc.explicit {
				ctx = WithAccountConcurrencyWrite(ctx, &tc.requested)
			}
			incoming := &Account{Concurrency: tc.requested}
			current := &Account{Concurrency: 1, Extra: map[string]any{AccountRiskConcurrencyLimitExtraKey: 1}}
			MergeLockedAccountConcurrency(ctx, incoming, current)
			require.Equal(t, tc.want, incoming.Concurrency)
			require.Equal(t, tc.protected, accountRiskConcurrencyProtected(incoming))
		})
	}
}
