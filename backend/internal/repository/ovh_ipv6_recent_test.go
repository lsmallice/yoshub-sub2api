//go:build unit

package repository

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ovhipv6"
	"github.com/stretchr/testify/require"
)

func TestOvhPoolRetirementHistoryRemainsBoundedPerPool(t *testing.T) {
	db, repo, _ := ovhRepoFixture(t)
	ctx := context.Background()
	_, err := db.Exec(`INSERT INTO yoshub_ovh_ipv6_retirements(address,pool)
        SELECT inet '2001:db8::' + i, 'primary' FROM generate_series(1,1002) i
        UNION ALL SELECT inet '2001:db8:1::' + i, 'backup' FROM generate_series(1,1001) i`)
	require.NoError(t, err)
	_, err = db.Exec(`SELECT yoshub_trim_ipv6_retirements('primary'), yoshub_trim_ipv6_retirements('backup')`)
	require.NoError(t, err)
	for _, pool := range []ovhipv6.Pool{ovhipv6.Primary, ovhipv6.Backup} {
		var count int
		require.NoError(t, db.QueryRow("SELECT count(*) FROM yoshub_ovh_ipv6_retirements WHERE pool=$1", pool).Scan(&count))
		require.Equal(t, 1000, count)
		page, err := repo.ListIPv6Retirements(ovhipv6.WithPool(ctx, pool), 0)
		require.NoError(t, err)
		require.Len(t, page, 50)
		for _, row := range page {
			require.Equal(t, pool, row.Pool)
		}
		next, err := repo.ListIPv6Retirements(ovhipv6.WithPool(ctx, pool), page[49].ID)
		require.NoError(t, err)
		require.Less(t, next[0].ID, page[49].ID)
	}
}
