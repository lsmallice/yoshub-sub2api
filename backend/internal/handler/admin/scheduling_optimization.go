package admin

import (
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *SettingHandler) GetSchedulingOptimization(c *gin.Context) {
	if adminaccess.RestrictedFromContext(c.Request.Context()) != nil {
		response.Error(c, 403, "调度设置仅限完整管理员访问")
		return
	}
	settings, err := h.settingService.GetSchedulingOptimization(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	response.Success(c, settings)
}

func (h *SettingHandler) SetSchedulingOptimization(c *gin.Context) {
	if adminaccess.RestrictedFromContext(c.Request.Context()) != nil || adminaccess.IsReadOnly(c.Request.Context()) {
		response.Error(c, 403, "调度设置仅限完整管理员修改")
		return
	}
	var request struct {
		Enabled        *bool                                 `json:"enabled" binding:"required"`
		MinConcurrency *int                                  `json:"min_concurrency" binding:"required"`
		Rules          *[]service.SchedulingOptimizationRule `json:"rules" binding:"required"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		response.BadRequest(c, "须提供总开关、最低保留并发和规则列表")
		return
	}
	settings, err := h.settingService.SetSchedulingOptimization(c.Request.Context(), service.SchedulingOptimizationSettings{
		Enabled: *request.Enabled, MinConcurrency: *request.MinConcurrency, Rules: *request.Rules,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	middleware.SetAuditAction(c, "admin.accounts.scheduling_optimization.update")
	c.Header("Cache-Control", "no-store")
	response.Success(c, settings)
}
