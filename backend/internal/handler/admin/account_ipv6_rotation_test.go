package admin

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountHandlerIPv6RotationEdit(t *testing.T) {
	for _, restricted := range []bool{false, true} {
		admin := newStubAdminService()
		router := setupAccountMixedChannelRouter(admin)
		req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/accounts/7", bytes.NewBufferString(`{"ipv6_rotation":{"enabled":true,"interval_minutes":37,"proxy_mode":"ovh_ipv6_same_pool"}}`))
		req.Header.Set("Content-Type", "application/json")
		if restricted {
			req = req.WithContext(adminaccess.WithPrincipal(req.Context(), &adminaccess.Principal{}))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if restricted {
			require.Equal(t, http.StatusForbidden, rec.Code)
			require.Nil(t, admin.lastUpdateAccountInput)
		} else {
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Equal(t, &service.AccountIPv6RotationConfig{Enabled: true, IntervalMinutes: 37, ProxyMode: "ovh_ipv6_same_pool"}, admin.lastUpdateAccountInput.IPv6Rotation)
		}
	}
}
