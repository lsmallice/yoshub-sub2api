package ipv6egress

import (
	"context"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestExpandedPrefixPreservesOldLeasesAndSkipsBridge(t *testing.T) {
	cfg := testConfig(t)
	cfg.Prefix = "2001:db8:0:a401::/64"
	addresses := &fakeAddresses{owned: make(map[string]bool)}
	dep := Dependencies{Addresses: addresses, Probe: func(context.Context, string) error { return nil }}
	agent, err := Open(cfg, true, dep)
	require.NoError(t, err)
	ctx := context.Background()
	old, err := agent.Create(ctx)
	require.NoError(t, err)
	_, err = agent.Activate(old.ID)
	require.NoError(t, err)
	retired, err := agent.Create(ctx)
	require.NoError(t, err)
	_, err = agent.Retire(ctx, retired.ID)
	require.NoError(t, err)
	require.NoError(t, agent.Close())
	cfg.AllocationPrefix = "2001:db8:0:a400::/56"
	agent, err = Open(cfg, false, dep)
	require.NoError(t, err)
	defer agent.Close()
	agent.Reconcile(ctx)
	require.Equal(t, cfg.AllocationPrefix, agent.Status().Prefix)
	active, err := agent.Activate(old.ID)
	require.NoError(t, err)
	require.Equal(t, old.Address, active.Address)
	_, err = agent.Activate(retired.ID)
	require.Error(t, err)
	next, err := agent.Create(ctx)
	require.NoError(t, err)
	require.Equal(t, "2001:db8:0:a401::3", next.Address)
	addr, err := cfg.address("18446744073709551616")
	require.NoError(t, err)
	require.Equal(t, "2001:db8:0:a402::", addr.String())
	last, err := cfg.address("4703919738795935662079")
	require.NoError(t, err)
	require.Equal(t, "2001:db8:0:a4ff:ffff:ffff:ffff:ffff", last.String())
	_, err = cfg.address("4703919738795935662080")
	require.Error(t, err)
}
