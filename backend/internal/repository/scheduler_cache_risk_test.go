//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestRiskFallbackInvalidatesOnlyAffectedBucketsAndFencesOldWriters(t *testing.T) {
	ctx := context.Background()
	cache, redis := newSchedulerCacheUnitWithRedis(t)
	old := memoTestAccountOn(service.PlatformOpenAI, 1, "old")
	fallback := old
	fallback.ID, fallback.Type, fallback.GroupIDs = 99, service.AccountTypeAPIKey, []int64{7, 8}
	buckets := []service.SchedulerBucket{
		{GroupID: 7, Platform: service.PlatformOpenAI, Mode: service.SchedulerModeSingle},
		{GroupID: 8, Platform: service.PlatformOpenAI, Mode: service.SchedulerModeForced},
		{GroupID: 0, Platform: service.PlatformOpenAI, Mode: service.SchedulerModeSingle},
		{GroupID: 9, Platform: service.PlatformOpenAI, Mode: service.SchedulerModeSingle},
		{GroupID: 7, Platform: service.PlatformAnthropic, Mode: service.SchedulerModeSingle},
	}
	tokens := make([]service.SchedulerBucketWriteToken, len(buckets))
	oldKeys := make([]string, len(buckets))
	for i, bucket := range buckets {
		memoPublish(t, cache, bucket, old)
		memoRead(t, cache, bucket) // Prime the in-process memo, too.
		var err error
		tokens[i], err = cache.CaptureBucketWriteToken(ctx, bucket)
		require.NoError(t, err)
		active, err := redis.Get(schedulerBucketKey(schedulerActivePrefix, bucket))
		require.NoError(t, err)
		oldKeys[i] = schedulerSnapshotPrefix + bucket.String() + ":v" + active
	}
	require.NoError(t, cache.InvalidateAccountBuckets(ctx, []*service.Account{&fallback}))
	for i, bucket := range buckets {
		if i >= 3 {
			require.Len(t, memoRead(t, cache, bucket), 1)
			continue
		}
		memoRequireMiss(t, cache, bucket)
		require.Equal(t, time.Duration(snapshotGraceTTLSeconds)*time.Second, redis.TTL(oldKeys[i]))
		require.ErrorIs(t, cache.SetSnapshot(ctx, bucket, tokens[i], []service.Account{old}), service.ErrSchedulerBucketWriteFenced)
		memoPublish(t, cache, bucket, fallback)
		visible := memoRead(t, cache, bucket)
		require.Len(t, visible, 1)
		require.Equal(t, fallback.ID, visible[0].ID)
	}
}

func TestRiskFallbackInvalidationCannotReopenRetiredBucket(t *testing.T) {
	ctx := context.Background()
	cache, redis := newSchedulerCacheUnitWithRedis(t)
	bucket := service.SchedulerBucket{GroupID: 7, Platform: service.PlatformOpenAI, Mode: service.SchedulerModeSingle}
	a := memoTestAccountOn(service.PlatformOpenAI, 99, "fallback")
	a.GroupIDs = []int64{7}
	memoPublish(t, cache, bucket, a)
	require.NoError(t, cache.RetireBucket(ctx, bucket))
	// Model retirement racing with the invalidator's bucket-list read.
	redis.SAdd(schedulerBucketSetKey, bucket.String())
	require.NoError(t, cache.InvalidateAccountBuckets(ctx, []*service.Account{&a}))
	_, err := cache.CaptureBucketWriteToken(ctx, bucket)
	require.ErrorIs(t, err, service.ErrSchedulerBucketRetired)
	memoRequireMiss(t, cache, bucket)
}
