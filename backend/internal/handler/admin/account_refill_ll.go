package admin

import (
	"context"
	"net/http"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
)

func (h *AccountHandler) GetLLRefillCatalog(c *gin.Context) {
	svc, ok := h.refillForRequest(c)
	if !ok {
		return
	}
	c.Header("Cache-Control", "no-store")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()
	view, err := svc.CatalogLL(ctx)
	if err != nil {
		refillResponseError(c, err)
		return
	}
	response.Success(c, view)
}

func (h *AccountHandler) ConfigureLLRefill(c *gin.Context) {
	svc, ok := h.refillForRequest(c)
	if !ok {
		return
	}
	var req struct {
		BaseURL     string `json:"base_url"`
		APIToken    string `json:"api_token"`
		FundingMode string `json:"funding_mode"`
		Revision    int64  `json:"revision"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 8192)
	if c.ShouldBindJSON(&req) != nil {
		response.BadRequest(c, "LL 连接设置无效")
		return
	}
	middleware.SetAuditAction(c, "admin.accounts.refill.ll.configure")
	ctx, cancel := context.WithTimeout(c.Request.Context(), 60*time.Second)
	defer cancel()
	if err := svc.ConfigureLL(ctx, req.BaseURL, req.APIToken, req.FundingMode, req.Revision); err != nil {
		refillResponseError(c, err)
		return
	}
	h.GetAccountRefill(c)
}
