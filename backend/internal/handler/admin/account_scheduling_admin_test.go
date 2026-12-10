//go:build unit

package admin

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type schedulingAdminStub struct {
	service.AdminService
	calls    int
	accounts []*service.Account
}

func (s *schedulingAdminStub) GetAccountsByIDs(context.Context, []int64) ([]*service.Account, error) {
	s.calls++
	if s.accounts != nil {
		return s.accounts, nil
	}
	return []*service.Account{{ID: 1, Credentials: map[string]any{"access_token": "NEVER_RETURN"}, Extra: map[string]any{"supplier_secret": "NEVER_RETURN"}}}, nil
}
func (s *schedulingAdminStub) AccountSchedulingCandidates(context.Context, int64, string) ([]service.Account, error) {
	s.calls++
	return []service.Account{{ID: 1, Credentials: map[string]any{"access_token": "NEVER_RETURN"}}}, nil
}
func (s *schedulingAdminStub) GetProxyBindingLimits(context.Context, []int64) ([]service.ProxyBindingLimit, error) {
	s.calls++
	return []service.ProxyBindingLimit{{ProxyID: 1, MaxAccounts: 1}}, nil
}
func (s *schedulingAdminStub) SetProxyBindingLimits(context.Context, []int64, int) error {
	s.calls++
	return nil
}

func TestSchedulingExtensionEndpointsRedactAndRejectScopedKeys(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, scoped := range []bool{false, true} {
		s := &schedulingAdminStub{}
		h := &AccountHandler{adminService: s}
		p := &ProxyHandler{adminService: s}
		r := gin.New()
		if scoped {
			r.Use(func(c *gin.Context) {
				c.Request = c.Request.WithContext(adminaccess.WithPrincipal(c.Request.Context(), &adminaccess.Principal{}))
				c.Next()
			})
		}
		r.POST("/metadata", h.GetAccountSchedulingMetadata)
		r.GET("/preview", h.GetAccountSchedulingPreview)
		r.POST("/limits", p.GetProxyBindingLimits)
		r.PUT("/limits", p.SetProxyBindingLimits)
		for _, tc := range []struct{ method, path, body string }{
			{"POST", "/metadata", `{"account_ids":[1]}`}, {"GET", "/preview", ""},
			{"POST", "/limits", `{"proxy_ids":[1]}`}, {"PUT", "/limits", `{"proxy_ids":[1],"max_accounts":2}`},
		} {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			expected := 200
			if scoped {
				expected = 403
			}
			require.Equal(t, expected, w.Code, w.Body.String())
			require.NotContains(t, w.Body.String(), "NEVER_RETURN")
			require.NotContains(t, w.Body.String(), "credentials")
		}
		if scoped {
			require.Zero(t, s.calls)
		}
	}
}

func TestSchedulingMetadataRejectsUnboundedOrInvalidIDs(t *testing.T) {
	h := &AccountHandler{adminService: &schedulingAdminStub{}}
	r := gin.New()
	r.POST("/metadata", h.GetAccountSchedulingMetadata)
	for _, body := range []string{`{}`, `{"account_ids":[0]}`, `{"account_ids":[1,1]}`, `{"account_ids":[1.5]}`, `{"account_ids":[1],"group_id":-1}`, `{"account_ids":[1],"group_id":2.5}`} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/metadata", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.Equal(t, 400, w.Code, w.Body.String())
	}
}

func TestSchedulingMetadataReturnsCapacityToFullAndReadOnlyAdmins(t *testing.T) {
	for _, readOnly := range []bool{false, true} {
		h := &AccountHandler{
			adminService:       &schedulingAdminStub{accounts: []*service.Account{{ID: 1, Concurrency: 100, GroupIDs: []int64{2}, Credentials: map[string]any{"access_token": "NEVER_RETURN"}}}},
			concurrencyService: service.NewConcurrencyService(nil),
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/metadata", strings.NewReader(`{"account_ids":[1],"group_id":2}`))
		c.Request.Header.Set("Content-Type", "application/json")
		if readOnly {
			c.Request = c.Request.WithContext(adminaccess.WithReadOnly(c.Request.Context()))
		}
		h.GetAccountSchedulingMetadata(c)
		require.Equal(t, 200, w.Code)
		var out struct {
			Data []service.AccountSchedulingMetadata `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		require.Len(t, out.Data, 1)
		require.NotNil(t, out.Data[0].Capacity)
		require.Equal(t, 100, out.Data[0].Capacity.NormalConcurrency)
		require.Equal(t, 100, out.Data[0].Capacity.EffectiveConcurrency)
		require.Nil(t, out.Data[0].Optimization)
		require.Contains(t, w.Header().Get("Cache-Control"), "no-store")
		require.NotContains(t, w.Body.String(), "NEVER_RETURN")
	}
}

func TestSchedulingMetadataReadOnlyDoesNotExposePrivateLeaseFields(t *testing.T) {
	expiry := time.Now().Add(time.Hour)
	h := &AccountHandler{adminService: &schedulingAdminStub{accounts: []*service.Account{{ID: 1, ExpiresAt: &expiry, Extra: map[string]any{service.AccountManualPriorityExtraKey: 42}}}}}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("POST", "/metadata", strings.NewReader(`{"account_ids":[1]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	c.Request = c.Request.WithContext(adminaccess.WithReadOnly(c.Request.Context()))
	h.GetAccountSchedulingMetadata(c)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"source_expires_at":null`)
	require.NotContains(t, w.Body.String(), `"manual_priority"`)
	require.NotContains(t, w.Body.String(), "NEVER_RETURN")
}
