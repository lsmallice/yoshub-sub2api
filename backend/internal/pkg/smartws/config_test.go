package smartws

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestIndependentPoolEnvironment(t *testing.T) {
	for _, tc := range []struct {
		name string
		env  map[string]string
		bad  bool
	}{
		{"defaults", nil, false},
		{"cag", map[string]string{
			"SMARTWS_MAX_CONNS_PER_IDENTITY": "256", "SMARTWS_MAX_CONNS_PER_ACCOUNT": "512",
			"SMARTWS_MAX_CONNS_GLOBAL": "8192", "SMARTWS_WAIT_TIMEOUT_MS": "5000", "SMARTWS_COLD_WAIT_TIMEOUT_MS": "1000",
		}, false},
		{"empty", map[string]string{"SMARTWS_WAIT_TIMEOUT_MS": ""}, true},
		{"invalid", map[string]string{"SMARTWS_MAX_CONNS_GLOBAL": "secret-invalid-value"}, true},
		{"negative", map[string]string{"SMARTWS_COLD_WAIT_TIMEOUT_MS": "-1"}, true},
		{"zero_capacity", map[string]string{"SMARTWS_MAX_CONNS_PER_IDENTITY": "0"}, true},
		{"huge", map[string]string{"SMARTWS_MAX_CONNS_GLOBAL": "9999999999999999999999999"}, true},
		{"account_too_small", map[string]string{"SMARTWS_MAX_CONNS_PER_ACCOUNT": "32"}, true},
		{"global_too_small", map[string]string{"SMARTWS_MAX_CONNS_GLOBAL": "128"}, true},
		{"cold_too_long", map[string]string{"SMARTWS_COLD_WAIT_TIMEOUT_MS": "3000"}, true},
		{"wait_too_long", map[string]string{"SMARTWS_WAIT_TIMEOUT_MS": "30001"}, true},
		{"no_wait", map[string]string{"SMARTWS_WAIT_TIMEOUT_MS": "0"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := defaultPoolConfig()
			err := configurePoolEnvironment(&c, func(name string) (string, bool) { v, ok := tc.env[name]; return v, ok })
			if tc.bad {
				require.Error(t, err)
				require.NotContains(t, err.Error(), "secret-invalid-value")
				require.Equal(t, 64, c.perKey, "invalid configuration must not apply partially")
				require.Equal(t, 2500*time.Millisecond, c.wait)
				return
			}
			require.NoError(t, err)
			p := newPool(c)
			t.Cleanup(p.Close)
			stats := p.Stats()
			require.Equal(t, 2, stats["dial_concurrency_per_capability"])
			require.Equal(t, 0.9, stats["dial_rate_per_second"])
			require.Equal(t, 2, stats["dial_burst"])
			require.Equal(t, 256, stats["wait_limit"])
			require.Equal(t, 32, stats["wait_account_limit"])
			require.Equal(t, 64<<20, stats["wait_bytes_limit"])
			if tc.name == "cag" {
				require.Equal(t, 256, stats["identity_capacity"])
				require.Equal(t, 512, stats["account_capacity"])
				require.Equal(t, 8192, stats["capacity_limit"])
				require.EqualValues(t, 5000, stats["wait_limit_ms"])
				require.EqualValues(t, 1000, stats["cold_wait_limit_ms"])
			} else {
				require.Equal(t, 64, stats["identity_capacity"])
				require.Zero(t, stats["cold_wait_limit_ms"])
			}
		})
	}
}

func TestNewPoolFromEnvRejectsBeforeStarting(t *testing.T) {
	t.Setenv("SMARTWS_MAX_CONNS_PER_ACCOUNT", "not-an-integer")
	p, err := NewPoolFromEnv()
	require.Nil(t, p)
	require.ErrorContains(t, err, "SMARTWS_MAX_CONNS_PER_ACCOUNT")
}
