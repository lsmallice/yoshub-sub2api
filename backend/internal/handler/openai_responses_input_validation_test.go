package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	middleware "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func inputGuardConcurrencyCache(calls *atomic.Int32) *concurrencyCacheMock {
	return &concurrencyCacheMock{
		acquireUserSlotFn: func(context.Context, int64, int, string) (bool, error) {
			calls.Add(1)
			return false, errors.New("must not acquire user slot")
		},
		acquireAccountSlotFn: func(context.Context, int64, int, string) (bool, error) {
			calls.Add(1)
			return false, errors.New("must not acquire account slot")
		},
	}
}

func TestResponsesInputGuard_HTTPRejectsBeforeAdmission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, stream := range []bool{false, true} {
		for _, input := range []string{`42`, `true`, `false`} {
			t.Run(fmt.Sprintf("stream=%v/input=%s", stream, input), func(t *testing.T) {
				var slotCalls atomic.Int32
				h := newOpenAIHandlerForPreviousResponseIDValidation(t, inputGuardConcurrencyCache(&slotCalls))
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				body := fmt.Sprintf(`{"model":"gpt-6.2-sol","stream":%v,"input":%s}`, stream, input)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
				c.Request.Header.Set("Content-Type", "application/json")
				c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 101, User: &service.User{ID: 1}})
				c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
				h.Responses(c)
				require.Equal(t, http.StatusBadRequest, rec.Code)
				require.Equal(t, "invalid_request_error", gjson.Get(rec.Body.String(), "error.type").String())
				require.Contains(t, gjson.Get(rec.Body.String(), "error.message").String(), "input")
				require.Zero(t, slotCalls.Load(), "rejection must precede billing, account selection and all upstream dispatch")
			})
		}
	}
}

func TestResponsesInputGuard_WSFirstFrameRejectsBeforeAdmission(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, input := range []string{`42`, `true`, `false`} {
		t.Run(input, func(t *testing.T) {
			var slotCalls atomic.Int32
			h := newOpenAIHandlerForPreviousResponseIDValidation(t, inputGuardConcurrencyCache(&slotCalls))
			server := newOpenAIWSHandlerTestServer(t, h, middleware.AuthSubject{UserID: 1, Concurrency: 1})
			defer server.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			conn, _, err := coderws.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http")+"/openai/v1/responses", nil)
			require.NoError(t, err)
			defer conn.CloseNow()
			require.NoError(t, conn.Write(ctx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-6.2-sol","input":`+input+`}`)))
			_, _, err = conn.Read(ctx)
			var closeErr coderws.CloseError
			require.ErrorAs(t, err, &closeErr)
			require.Equal(t, coderws.StatusPolicyViolation, closeErr.Code)
			require.Contains(t, closeErr.Reason, "input")
			require.Zero(t, slotCalls.Load())
		})
	}
}

func TestResponsesInputGuard_WSRejectsSubsequentTurn(t *testing.T) {
	for _, mode := range []string{service.OpenAIWSIngressModeCtxPool, service.OpenAIWSIngressModePassthrough, service.OpenAIWSIngressModeHTTPBridge} {
		for _, input := range []string{`42`, `true`, `false`} {
			t.Run(mode+"/"+input, func(t *testing.T) {
				var slots atomic.Int32
				tc := openAIResponsesWSUsageLogCase{
					firstPayload:  `{"type":"response.create","model":"gpt-5.1","input":"hello"}`,
					secondPayload: `{"type":"response.create","model":"gpt-5.1","input":` + input + `}`,
					ingressMode:   mode, secondTurnCloseExpected: true, closeReason: "input",
					checkUserConcurrency: func(int) { slots.Add(1) },
				}
				if mode == service.OpenAIWSIngressModeHTTPBridge {
					tc.accountPlatform = service.PlatformGrok
					tc.group = compositeWSGroup("public-alias")
					tc.compositeResolver = compositeWSResolver(service.PlatformGrok, service.CompositeRouteEndpointResponses, "grok-4.3")
					tc.firstPayload = `{"type":"response.create","model":"public-alias","input":"hello"}`
					tc.secondPayload = `{"type":"response.create","model":"public-alias","input":` + input + `}`
				}
				runOpenAIResponsesWebSocketUsageLogCase(t, tc)
				require.EqualValues(t, 1, slots.Load(), "invalid follow-up must not start another turn")
			})
		}
	}
}

func TestResponsesInputGuard_WSValidationIsNotAccountFailure(t *testing.T) {
	err := &service.OpenAIResponsesInputValidationError{Param: "input", Message: "input must be a string or an array of objects"}
	wrapped := service.NewOpenAIWSClientCloseError(coderws.StatusPolicyViolation, err.Error(), err)
	require.False(t, shouldReportOpenAIWSProxyAccountFailure(wrapped))
	require.False(t, shouldReportOpenAIWSProxyAccountFailure(fmt.Errorf("relay: %w", wrapped)))
	require.True(t, shouldReportOpenAIWSProxyAccountFailure(errors.New("upstream connection failed")))
}

func TestResponsesInputGuard_DoesNotApplyToEmbeddings(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, input := range []string{`"hello"`, `["hello","world"]`, `[1,2,3]`, `[[1,2],[3,4]]`} {
		t.Run(input, func(t *testing.T) {
			var slotCalls atomic.Int32
			h := newOpenAIHandlerForPreviousResponseIDValidation(t, inputGuardConcurrencyCache(&slotCalls))
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"text-embedding-3-small","input":`+input+`}`))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 101, User: &service.User{ID: 1}})
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1, Concurrency: 1})
			h.Embeddings(c)
			// The fixture deliberately stops at concurrency admission, before any
			// upstream call. Native embeddings inputs must reach that checkpoint.
			require.EqualValues(t, 1, slotCalls.Load())
			require.NotContains(t, rec.Body.String(), "input must")
		})
	}
}
