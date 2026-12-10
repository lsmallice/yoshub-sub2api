package admin

import (
	"context"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ovhipv6"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func ipv6HistoryContext(c *gin.Context) (context.Context, bool) {
	ctx := c.Request.Context()
	if value := c.Query("pool"); value != "" {
		pool, ok := ovhipv6.ParsePool(value)
		if !ok {
			response.BadRequest(c, "IPv6 地址池无效")
			return nil, false
		}
		ctx = ovhipv6.WithPool(ctx, pool)
	}
	return ctx, true
}

func (h *ProxyHandler) GetOVHIPv6Storage(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
		response.Error(c, 403, "OVH IPv6 存储统计仅限完整管理员访问")
		return
	}
	svc, ok := h.adminService.(service.OVHIPv6StorageAdmin)
	if !ok {
		response.Error(c, 503, "OVH IPv6 存储统计不可用")
		return
	}
	ctx, valid := ipv6HistoryContext(c)
	if !valid {
		return
	}
	stats, err := svc.GetOVHIPv6Storage(ctx)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, stats)
}
