package service

import (
	"context"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

func (s *OpenAIGatewayService) SetPluginManager(manager *PluginManager) {
	s.pluginManager = manager
}

// doOpenAIUpstream 只在 OpenAI OAuth 能力绑定已启用时把真实请求交给插件。
// 插件返回标准 http.Response，响应解析、错误映射、SSE 和计费仍由现有核心链处理。
func (s *OpenAIGatewayService) doOpenAIUpstream(request *http.Request, proxyURL string, account *Account, responseContext ...*gin.Context) (response *http.Response, err error) {
	if account != nil && account.Platform == PlatformOpenAI {
		if err := request.Context().Err(); err != nil {
			return nil, err
		}
		ctx, cancel := context.WithCancel(request.Context())
		request = request.WithContext(ctx)
		defer func() {
			// Synthetic WS responses are observed at the actual handshake or frame.
			if err == nil && response != nil && response.StatusCode >= 400 && !isOpenAIHTTPWSResponse(response) {
				s.observeRiskHTTP(ctx, account, response)
			}
			if err != nil || response == nil || response.Body == nil {
				cancel()
				return
			}
			body := &openAICancelReadCloser{ReadCloser: response.Body, ctx: ctx, cancel: cancel}
			body.stopCancel = context.AfterFunc(ctx, func() { _ = body.close() })
			response.Body = body
		}()
	}
	groupID := refillSchedulingGroup(request.Context())
	if len(responseContext) > 0 && groupID == 0 {
		groupID = getOpenAIGroupIDFromContext(responseContext[0])
	}
	transportAccount := s.concurrencyService.refillTransportAccount(groupID, account)
	if s.pluginManager != nil {
		response, handled, err := s.pluginManager.RoundTripOpenAIOAuth(request.Context(), request, proxyURL, transportAccount)
		if handled {
			return response, err
		}
	}
	if len(responseContext) > 0 && responseContext[0] != nil && request.Method == http.MethodPost &&
		strings.HasSuffix(strings.TrimRight(request.URL.Path, "/"), "/responses") &&
		s.smartWSDecision(responseContext[0], account).Transport == OpenAIUpstreamTransportResponsesWebsocketV2 {
		return s.doOpenAIHTTPOverWS(responseContext[0], request, proxyURL, account)
	}
	// Compress only what goes over the wire, after every step that reads or
	// rewrites the body (including plugins) has run.
	if err := applyCodexRequestCompression(request, account); err != nil {
		return nil, err
	}
	return s.httpUpstream.Do(request, proxyURL, account.ID, transportAccount.Concurrency)
}

// doOpenAIAccountTestUpstream 让 OpenAI OAuth 账号测试与真实转发使用同一插件路径。
// API Key 和未命中插件的账号保持各自原有的 HTTPUpstream 行为。
func (s *AccountTestService) doOpenAIAccountTestUpstream(
	request *http.Request,
	proxyURL string,
	account *Account,
	useTLSFallback bool,
) (*http.Response, error) {
	if s.pluginManager != nil {
		response, handled, err := s.pluginManager.RoundTripOpenAIOAuth(request.Context(), request, proxyURL, account)
		if handled {
			return response, err
		}
	}
	if useTLSFallback {
		return s.httpUpstream.DoWithTLS(
			request,
			proxyURL,
			account.ID,
			account.Concurrency,
			s.tlsFPProfileService.ResolveTLSProfile(account),
		)
	}
	return s.httpUpstream.Do(request, proxyURL, account.ID, account.Concurrency)
}
