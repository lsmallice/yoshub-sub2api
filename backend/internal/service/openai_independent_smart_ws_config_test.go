//go:build unit

package service

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIndependentSmartWSEnvironmentIsLoadedOnce(t *testing.T) {
	t.Setenv("SMARTWS_MAX_CONNS_PER_IDENTITY", "256")
	t.Setenv("SMARTWS_MAX_CONNS_PER_ACCOUNT", "512")
	t.Setenv("SMARTWS_MAX_CONNS_GLOBAL", "8192")
	t.Setenv("SMARTWS_WAIT_TIMEOUT_MS", "5000")
	t.Setenv("SMARTWS_COLD_WAIT_TIMEOUT_MS", "1000")
	s := &OpenAIGatewayService{}
	p := s.getIndependentSmartWSPool()
	t.Cleanup(p.Close)
	require.Equal(t, 256, p.Stats()["identity_capacity"])
	require.Equal(t, 512, p.Stats()["account_capacity"])
	require.Equal(t, 8192, p.Stats()["capacity_limit"])
	require.EqualValues(t, 1000, p.Stats()["cold_wait_limit_ms"])
	t.Setenv("SMARTWS_MAX_CONNS_GLOBAL", "4096")
	require.Same(t, p, s.getIndependentSmartWSPool())
	require.Equal(t, 8192, s.independentSmartWSStats()["capacity_limit"])
}

func TestIndependentSmartWSInvalidEnvironmentRetainsAllDefaults(t *testing.T) {
	t.Setenv("SMARTWS_MAX_CONNS_PER_IDENTITY", "256")
	t.Setenv("SMARTWS_WAIT_TIMEOUT_MS", "bad")
	s := &OpenAIGatewayService{}
	p := s.getIndependentSmartWSPool()
	t.Cleanup(p.Close)
	require.Equal(t, 64, p.Stats()["identity_capacity"])
	require.EqualValues(t, 2500, p.Stats()["wait_limit_ms"])
	require.Zero(t, p.Stats()["cold_wait_limit_ms"])
}
