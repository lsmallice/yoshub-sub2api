package service

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/smartws"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

// SmartWS has a separate physical pool from native WS ingress. Account admission,
// proxy selection, request preparation and usage remain owned by the gateway.
func (s *OpenAIGatewayService) getIndependentSmartWSPool() *smartws.Pool {
	s.openaiSmartPoolOnce.Do(func() {
		if s.openaiSmartPool == nil {
			pool, err := smartws.NewPoolFromEnv()
			if err != nil {
				logger.L().Error("smart_ws.pool_config_invalid", zap.Error(err))
				pool = smartws.NewPool()
			}
			s.openaiSmartPool = pool
			logger.L().Info("smart_ws.pool_config", zap.Any("limits", pool.Stats()))
		}
	})
	return s.openaiSmartPool
}

func (s *OpenAIGatewayService) tryIndependentSmartWS(c *gin.Context, req *http.Request, raw, encoded []byte, proxyURL string, account *Account, observation *smartWSObservation, dispatch *smartWSDispatch) (*http.Response, bool, error) {
	// The caller has already checked group/account transport policy and built the
	// validated destination. Scope and proxy remain part of exact connection reuse.
	scope := fmt.Sprintf("group:%d/account:%d/key:%d/scope:%s", getOpenAIGroupIDFromContext(c), account.ID, getAPIKeyIDFromContext(c), c.GetString(openAIHTTPWSExecutionScopeKey))
	copyReq := req.Clone(req.Context())
	copyReq.Body = io.NopCloser(bytes.NewReader(raw))
	copyReq.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(raw)), nil }
	copyReq.ContentLength = int64(len(raw))
	headers, err := s.refreshOpenAIAgentIdentityHeaders(req.Context(), account, copyReq.Header)
	if err != nil {
		return nil, true, err
	}
	// HTTP request-scoped overrides may already have been expanded on req.
	// A pooled WebSocket must drop per-request identity and keep only the
	// connection-scoped overrides. Leave the original HTTP fallback untouched.
	account.ApplyHeaderOverrides(withHeaderOverrideConnectionScope(req.Context()), headers)
	copyReq.Header = headers
	var frameLimit int64
	if s.cfg != nil {
		frameLimit = s.cfg.Gateway.OpenAIWS.MaxUpstreamFrameBytes
	}
	var response *http.Response
	// Pool observers run on the serial reader. A synthesized terminal must use
	// the identity already delivered in response.created, if present.
	var createdID, createdModel string
	var createdAt int64
	readTimeout := time.Duration(config.DefaultSmartWSReadTimeoutSeconds) * time.Second
	if s.cfg != nil && s.cfg.Gateway.OpenAIWS.SmartWSReadTimeoutSeconds > 0 {
		readTimeout = time.Duration(s.cfg.Gateway.OpenAIWS.SmartWSReadTimeoutSeconds) * time.Second
	}
	dispatch.readTimeout = readTimeout
	var customError func([]byte)
	if cb, ok := c.Get(accountRiskCustomStreamKey); ok {
		customError, _ = cb.(func([]byte))
	}
	var alert401 func()
	if cb, ok := c.Get(accountRiskBusiness401); ok {
		alert401, _ = cb.(func())
	}
	response, handled, err := s.getIndependentSmartWSPool().TryWithOptions(copyReq, proxyURL, scope, smartws.Options{
		OnFallback: func(info smartws.FallbackInfo) {
			c.Set("openai_ws_transport_decision", "http")
			c.Set("openai_ws_transport_reason", "independent_smart_ws_"+info.Reason)
			c.Set("openai_ws_admission_wait_ms", info.Wait.Milliseconds())
			logger.FromContext(req.Context()).Info("smart_ws.http_fallback",
				zap.String("component", "service.independent_smart_ws"),
				zap.Int64("account_id", account.ID), zap.String("reason", info.Reason),
				zap.String("wait_reason", info.WaitReason), zap.Int64("admission_wait_ms", info.Wait.Milliseconds()),
				zap.Bool("cold_identity", info.Cold), zap.String("dispatch_state", "not_sent"),
				zap.Bool(logger.OpsSystemLogSkipField, true))
		},
		OnHandshake: func(status int, h http.Header, body []byte, dialErr error, elapsed time.Duration) {
			observation.m.handshakes.Add(1)
			if dialErr == nil && status == http.StatusSwitchingProtocols {
				recordOpenAIWSUpstreamMessageLimit(account.ID, h)
			}
			if dialErr != nil {
				observation.m.recordHandshakeFailure(status)
				dialErr = &openAIWSHandshakeError{Body: body, Err: dialErr}
			}
			s.getOpenAIWSConnPool().observeSmartWSHandshake(req.Context(), openAIWSAcquireRequest{Account: account, WSURL: copyReq.URL.String(), Headers: copyReq.Header, ProxyURL: proxyURL, IsolationKey: "http:" + scope}, dialErr == nil, status, h, dialErr, elapsed)
		},
		AllowTarget:   true,
		WireMessage:   encoded,
		ReadTimeout:   readTimeout,
		MaxFrameBytes: frameLimit,
		RequestLimitFromHeaders: func(headers http.Header) int64 {
			limit, _ := parseOpenAIWSMaxMessageBytes(headers)
			return limit
		},
		RequireWebSearch: account.IsOpenAIOAuthLike() && openAIWSWebSearchDeclared(encoded),
		OnFailure: func(first, tail []byte, uncertainTail bool) []byte {
			if uncertainTail {
				dispatch.accepted.Store(true)
				dispatch.replayUnsafe.Store(true)
				dispatch.reasoningReplayUnsafe.Store(true)
			}
			first = dispatch.failurePayload(first)
			wire := first
			if c.GetBool(smartWSClientResponsesStreamKey) {
				wire = smartWSBillableFailureFrame(first, tail, createdID, createdModel, createdAt)
			}
			rememberSmartWSHTTPFailure(c, response.Header, raw, first, tail, wire, observation.start)
			return wire
		},
		OnDispatch: func() {
			observation.dispatched = true
			// HTTP requests carry their full input, including Chat conversion.
			// Usage, tool execution, visible output and continuations still close
			// the recovery window before a retry can reach the account handler.
			dispatch.httpPreOutputRecovery = c.Request.Method == http.MethodPost &&
				(strings.HasSuffix(strings.TrimRight(c.Request.URL.Path, "/"), "/responses") ||
					strings.HasSuffix(strings.TrimRight(c.Request.URL.Path, "/"), "/chat/completions") ||
					strings.HasSuffix(strings.TrimRight(c.Request.URL.Path, "/"), "/messages")) &&
				gjson.GetBytes(raw, "previous_response_id").String() == ""
			dispatch.state.Store(smartWSMayBeSent)
		},
		OnEvent: func(payload []byte, controlWithWork bool) {
			if controlWithWork {
				// A mislabeled tool/output frame is not permission to replay.
				dispatch.accepted.Store(true)
				dispatch.replayUnsafe.Store(true)
				dispatch.reasoningReplayUnsafe.Store(true)
			}
			dispatch.observe(c, payload)
			observation.event(payload)
			typ := gjson.GetBytes(payload, "type").String()
			if typ == "response.created" {
				createdID = smartWSResponseID(payload)
				createdModel = gjson.GetBytes(payload, "response.model").Str
				createdAt = gjson.GetBytes(payload, "response.created_at").Int()
			}
			if typ == "error" || typ == "response.failed" {
				if customError != nil {
					customError(payload)
				}
				if alert401 != nil && explicitStream401(payload) {
					alert401()
				}
			}
			if response != nil {
				rememberSmartWSHTTPUsage(c, response.Header, raw, payload, observation.start, true)
			}
			if isOpenAIWSTerminalEvent(typ) || typ == "error" {
				dispatch.state.Store(smartWSTerminal)
			} else {
				// Metadata drained after an explicit error cannot reopen the turn.
				dispatch.state.CompareAndSwap(smartWSMayBeSent, smartWSReceived)
			}
		},
	})
	if err != nil {
		dispatch.observeReadError(err)
		return response, handled, smartWSUncertainError(err)
	}
	if !handled {
		return nil, false, nil
	}
	if response != nil && response.Header.Get("X-Sub2-Upstream-Transport") == "websocket" {
		observation.reused = response.Header.Get("X-Sub2-WS-Reused") == "true"
		response.Header.Del("X-Sub2-WS-Reused")
		response.Header.Del("X-Sub2-Upstream-Transport")
		response.Request = copyReq.WithContext(context.WithValue(copyReq.Context(), openAIHTTPWSTransportKey{}, true))
		c.Set(OpsOpenAIWSConnReusedKey, observation.reused)
		c.Set("openai_ws_transport_decision", string(OpenAIUpstreamTransportResponsesWebsocketV2))
		c.Set("openai_ws_transport_reason", "independent_smart_ws")
		// Inspect one complete event before opening downstream SSE. An immediate
		// rejection keeps its HTTP status and never triggers a happy notification.
		source := response.Body
		reader := bufio.NewReader(source)
		var first bytes.Buffer
		var payload []byte
		for first.Len() <= 16<<20 {
			line, readErr := reader.ReadString('\n')
			_, _ = first.WriteString(line)
			if strings.HasPrefix(line, "data: ") {
				payload = append(payload, []byte(strings.TrimSpace(strings.TrimPrefix(line, "data: ")))...)
			}
			if readErr != nil {
				dispatch.observeReadError(readErr)
				_ = source.Close()
				return nil, true, smartWSUncertainError(readErr)
			}
			if line == "\n" {
				break
			}
		}
		if first.Len() > 16<<20 {
			_ = source.Close()
			return nil, true, smartWSUncertainError(errors.New("upstream event exceeds limit"))
		}
		typ := gjson.GetBytes(payload, "type").String()
		if typ == "error" || typ == "response.failed" {
			_ = source.Close()
			return openAIHTTPWSErrorResponse(copyReq, openAIHTTPWSEventErrorStatus(payload), response.Header, payload), true, nil
		}
		response.Body = &smartWSPrefixedBody{Reader: io.MultiReader(bytes.NewReader(first.Bytes()), reader), Closer: source, dispatch: dispatch}
	} else if response != nil && response.StatusCode >= 400 {
		// This is an explicit handshake rejection, before generation dispatch.
		payload, readErr := io.ReadAll(io.LimitReader(response.Body, 64<<10))
		_ = response.Body.Close()
		if readErr != nil {
			return nil, true, readErr
		}
		response = smartWSHandshakeErrorResponse(copyReq, &openAIWSDialError{StatusCode: response.StatusCode, ResponseHeaders: response.Header, ResponseBody: payload})
	}
	return response, true, nil
}

// A pool has its own counters; the surrounding gateway retains actual-content
// latency samples and native metrics instead of mixing two capacity budgets.
func (s *OpenAIGatewayService) independentSmartWSStats() map[string]any {
	if s == nil {
		return nil
	}
	return s.getIndependentSmartWSPool().Stats()
}

type smartWSPrefixedBody struct {
	io.Reader
	io.Closer
	dispatch *smartWSDispatch
}

func (b *smartWSPrefixedBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	b.dispatch.observeReadError(err)
	return n, err
}
