package middleware

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestRequestBodyLimitRejectsOversizedBodies(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const limit = 8

	for _, unknownLength := range []bool{false, true} {
		name := "content length"
		if unknownLength {
			name = "unknown content length"
		}
		t.Run(name, func(t *testing.T) {
			router := gin.New()
			router.POST("/", RequestBodyLimit(limit), func(c *gin.Context) {
				c.Status(http.StatusNoContent)
			})

			request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(strings.Repeat("x", limit+1)))
			if unknownLength {
				request.ContentLength = -1
			}
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)

			if recorder.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("status = %d, want %d; body: %s", recorder.Code, http.StatusRequestEntityTooLarge, recorder.Body.String())
			}
			if !strings.Contains(recorder.Body.String(), "REQUEST_TOO_LARGE") {
				t.Fatalf("response missing stable error code: %s", recorder.Body.String())
			}
		})
	}
}

func TestRequestBodyLimitReplaysAcceptedBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/", RequestBodyLimit(16), func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.Data(http.StatusOK, "text/plain", body)
	})

	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("payload"))
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", recorder.Code, http.StatusOK, recorder.Body.String())
	}
	if recorder.Body.String() != "payload" {
		t.Fatalf("body = %q, want %q", recorder.Body.String(), "payload")
	}
}

func TestRequestBodyLimitLeavesGETRequestsAlone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/", RequestBodyLimit(1), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	request := httptest.NewRequest(http.MethodGet, "/", strings.NewReader("large continuation body"))
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusNoContent)
	}
}

// Sweep E5: when an earlier middleware (the audit capture) has already buffered
// the complete request body and stashed it, RequestBodyLimit must reuse that
// buffer instead of reading and buffering a second copy. Measured as allocations
// per invocation over a 256 KiB payload: the reuse path performs no io.ReadAll
// (~2 allocs/run), the double-buffer path pays the full ReadAll growth (23).
func TestRequestBodyLimitReusesBufferedBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const limit = int64(1 << 20)
	body := bytes.Repeat([]byte("x"), 256<<10) // 256 KiB
	handler := RequestBodyLimit(limit)

	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.ContentLength = int64(len(body))
	req.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), strings.NewReader("")))
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = req
	SetBufferedRequestBody(ctx, body)

	// runs must stay small: each call advances gin's internal int8 handler index,
	// and the same context is reused so the allocations measured are only the
	// handler's own.
	allocs := testing.AllocsPerRun(25, func() {
		handler(ctx)
	})
	const budget = 8 // between the second-ReadAll path (~13) and buffer reuse (~2)
	if allocs > budget {
		t.Fatalf("RequestBodyLimit over a pre-buffered body = %.0f allocs/run, want <= %d: reuse the audit buffer instead of buffering a second copy", allocs, budget)
	}
	t.Logf("allocs/run = %.2f (pre-fix second ReadAll 23, reuse target ~2)", allocs)
}

// Sweep E5 regression guard: reusing a stashed buffer must still deliver the
// original body to the route handler.
func TestRequestBodyLimitReplayingStashedBodyServesOriginal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		SetBufferedRequestBody(c, []byte("payload-from-audit"))
		c.Next()
	})
	router.POST("/", RequestBodyLimit(64), func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.Data(http.StatusOK, "text/plain", body)
	})

	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("payload-from-audit"))
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", recorder.Code, recorder.Body.String())
	}
	if recorder.Body.String() != "payload-from-audit" {
		t.Fatalf("body = %q, want %q", recorder.Body.String(), "payload-from-audit")
	}
}
