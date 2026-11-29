package repository

import (
	"context"
	"slices"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/redis/go-redis/v9"
)

var invalidateRiskBucketScript = redis.NewScript(`
if redis.call('EXISTS', KEYS[4]) == 1 then return 0 end
local epoch = tonumber(redis.call('GET', KEYS[1])) or 1
redis.call('SET', KEYS[1], tostring(epoch + 1))
local active = redis.call('GET', KEYS[3])
if active then redis.call('EXPIRE', ARGV[1] .. active, tonumber(ARGV[2])) end
redis.call('DEL', KEYS[2], KEYS[3])
return 1
`)

// InvalidateAccountBuckets makes newly enabled fallbacks visible without waiting
// for the outbox poll. Fence pre-commit rebuilds, preserve retirement tombstones,
// and retain old sorted sets for readers that already captured their version.
func (c *schedulerCache) InvalidateAccountBuckets(ctx context.Context, accounts []*service.Account) error {
	buckets, err := c.ListBuckets(ctx)
	if err != nil {
		return err
	}
	pipe := c.rdb.TxPipeline()
	for _, bucket := range buckets {
		if !slices.ContainsFunc(accounts, func(a *service.Account) bool {
			return a != nil && bucket.Platform == a.Platform && (bucket.GroupID == 0 || slices.Contains(a.GroupIDs, bucket.GroupID))
		}) {
			continue
		}
		invalidateRiskBucketScript.Eval(ctx, pipe, []string{
			schedulerBucketKey(schedulerEpochPrefix, bucket), schedulerBucketKey(schedulerReadyPrefix, bucket),
			schedulerBucketKey(schedulerActivePrefix, bucket), schedulerBucketKey(schedulerRetiredPrefix, bucket),
		}, schedulerSnapshotPrefix+bucket.String()+":v", snapshotGraceTTLSeconds)
	}
	_, err = pipe.Exec(ctx)
	return err
}
