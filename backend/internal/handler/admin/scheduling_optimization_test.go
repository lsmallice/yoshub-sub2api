package admin

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSchedulingOptimizationAdminValidationAndPermissions(t *testing.T) {
	gin.SetMode(gin.TestMode)
	valid := `{"enabled":true,"min_concurrency":1,"rules":[{"used_percent":95,"reduce_by":20},{"used_percent":90,"reduce_by":10}]}`
	for _, tc := range []struct {
		name, body             string
		scoped, readOnly, fail bool
		status, writes         int
	}{
		{"save", valid, false, false, false, 200, 1},
		{"disable", `{"enabled":false,"min_concurrency":1,"rules":[]}`, false, false, false, 200, 1},
		{"missing", `{}`, false, false, false, 400, 0},
		{"null", `{"enabled":true,"min_concurrency":1,"rules":null}`, false, false, false, 400, 0},
		{"empty_enabled", `{"enabled":true,"min_concurrency":1,"rules":[]}`, false, false, false, 400, 0},
		{"zero_floor", strings.Replace(valid, `"min_concurrency":1`, `"min_concurrency":0`, 1), false, false, false, 400, 0},
		{"duplicate", strings.Replace(valid, `"used_percent":95`, `"used_percent":90`, 1), false, false, false, 400, 0},
		{"fractional_reduction", strings.Replace(valid, `"reduce_by":20`, `"reduce_by":1.5`, 1), false, false, false, 400, 0},
		{"scoped", valid, true, false, false, 403, 0},
		{"read_only", valid, false, true, false, 403, 0},
		{"storage_failure", valid, false, false, true, 500, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &astraPriorityHandlerRepo{fail: tc.fail}
			h := &SettingHandler{settingService: service.NewSettingService(repo, nil)}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPut, "/accounts/scheduling-optimization", strings.NewReader(tc.body))
			c.Request.Header.Set("Content-Type", "application/json")
			if tc.scoped {
				c.Request = c.Request.WithContext(adminaccess.WithPrincipal(c.Request.Context(), &adminaccess.Principal{KeyID: "scoped"}))
			}
			if tc.readOnly {
				c.Request = c.Request.WithContext(adminaccess.WithReadOnly(c.Request.Context()))
			}
			h.SetSchedulingOptimization(c)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			require.Equal(t, tc.writes, repo.calls)
			if tc.status == 200 {
				var out struct {
					Data service.SchedulingOptimizationSettings `json:"data"`
				}
				require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
				if out.Data.Enabled {
					require.Equal(t, 90.0, out.Data.Rules[0].UsedPercent)
				}
				require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
			}
		})
	}
}

func TestSchedulingOptimizationReadPermissions(t *testing.T) {
	for _, scoped := range []bool{false, true} {
		h := &SettingHandler{settingService: service.NewSettingService(&astraPriorityHandlerRepo{}, nil)}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/accounts/scheduling-optimization", nil)
		c.Request = c.Request.WithContext(adminaccess.WithReadOnly(c.Request.Context()))
		if scoped {
			c.Request = c.Request.WithContext(adminaccess.WithPrincipal(c.Request.Context(), &adminaccess.Principal{KeyID: "scoped"}))
		}
		h.GetSchedulingOptimization(c)
		if scoped {
			require.Equal(t, 403, w.Code)
		} else {
			require.Equal(t, 200, w.Code)
			require.Contains(t, w.Body.String(), `"enabled":false`)
		}
	}
	path := "/api/v1/admin/accounts/scheduling-optimization"
	require.True(t, adminaccess.ReadOnlyRouteAllowed("GET", path))
	require.False(t, adminaccess.ReadOnlyRouteAllowed("PUT", path))
	require.True(t, adminaccess.ReadOnlyRouteAllowed("POST", "/api/v1/admin/accounts/scheduling-metadata"))
}
