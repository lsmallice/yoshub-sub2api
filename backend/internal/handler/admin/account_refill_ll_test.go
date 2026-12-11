//go:build unit

package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestLLRefillHandlerRejectsRestrictedAccessBeforeSupplierCalls(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := &refillDownloadStore{}
	h := &AccountHandler{accountRefill: service.NewAccountRefillService(store, nil, nil, nil, nil, nil, nil)}
	router := gin.New()
	router.GET("/ll/products", h.GetLLRefillCatalog)
	router.PUT("/ll", h.ConfigureLLRefill)
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		path := "/ll"
		if method == http.MethodGet {
			path += "/products"
		}
		req := httptest.NewRequest(method, path, strings.NewReader(`{"base_url":"https://market.example.test","api_token":"mk_fixture","funding_mode":"auto","revision":1}`))
		req = req.WithContext(adminaccess.WithPrincipal(req.Context(), &adminaccess.Principal{KeyID: "restricted"}))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusForbidden, rec.Code)
		require.Zero(t, store.writes)
	}
}
