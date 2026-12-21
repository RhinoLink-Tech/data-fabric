package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestCorsAllowsAndExposesCorrelationID(t *testing.T) {
	gin.SetMode(gin.TestMode)

	router := gin.New()
	router.Use(CorrelationID(), Cors())
	router.GET("/resource", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	preflight := httptest.NewRequest(http.MethodOptions, "/resource", nil)
	preflight.Header.Set("Origin", "https://client.example")
	preflight.Header.Set("Access-Control-Request-Method", http.MethodGet)
	preflight.Header.Set("Access-Control-Request-Headers", "X-Correlation-ID")
	preflightRecorder := httptest.NewRecorder()
	router.ServeHTTP(preflightRecorder, preflight)

	if preflightRecorder.Code != http.StatusNoContent {
		t.Errorf("preflight status = %d, want %d", preflightRecorder.Code, http.StatusNoContent)
	}
	if got := preflightRecorder.Header().Get("Access-Control-Allow-Headers"); !strings.Contains(got, "X-Correlation-ID") {
		t.Errorf("Access-Control-Allow-Headers = %q, want it to contain X-Correlation-ID", got)
	}

	request := httptest.NewRequest(http.MethodGet, "/resource", nil)
	request.Header.Set("Origin", "https://client.example")
	request.Header.Set("X-Correlation-ID", "client-supplied-id")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	if got := recorder.Header().Get("X-Correlation-ID"); got != "client-supplied-id" {
		t.Errorf("X-Correlation-ID = %q, want %q", got, "client-supplied-id")
	}
	if got := recorder.Header().Get("Access-Control-Expose-Headers"); !strings.Contains(got, "X-Correlation-ID") {
		t.Errorf("Access-Control-Expose-Headers = %q, want it to contain X-Correlation-ID", got)
	}
}

// With an explicit allowlist the wildcard must not be sent (S7): an origin
// outside the list gets no Access-Control-Allow-Origin at all, so the browser
// refuses to read the response, and a listed origin gets its own value echoed
// back with Vary: Origin so caches do not mix per-origin responses.
func TestCorsAllowlistEchoesOnlyConfiguredOrigins(t *testing.T) {
	gin.SetMode(gin.TestMode)

	router := gin.New()
	router.Use(Cors("https://app.example", "https://admin.example"))
	router.GET("/resource", func(c *gin.Context) {
		c.String(http.StatusOK, "ok")
	})

	req := func(method, origin string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "/resource", nil)
		r.Header.Set("Origin", origin)
		if method == http.MethodOptions {
			r.Header.Set("Access-Control-Request-Method", http.MethodGet)
			r.Header.Set("Access-Control-Request-Headers", "Authorization")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		return rec
	}

	for _, origin := range []string{"https://app.example", "https://admin.example"} {
		for _, method := range []string{http.MethodOptions, http.MethodGet} {
			rec := req(method, origin)
			if got := rec.Header().Get("Access-Control-Allow-Origin"); got != origin {
				t.Errorf("%s from %s: Access-Control-Allow-Origin = %q, want echoed %q", method, origin, got, origin)
			}
			if got := rec.Header().Get("Vary"); !strings.Contains(got, "Origin") {
				t.Errorf("%s from %s: Vary = %q, want it to contain Origin", method, origin, got)
			}
		}
	}

	for _, method := range []string{http.MethodOptions, http.MethodGet} {
		rec := req(method, "https://evil.example")
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got == "*" || got == "https://evil.example" {
			t.Errorf("%s from a disallowed origin: Access-Control-Allow-Origin = %q, want no header", method, got)
		}
	}

	// A request without an Origin is same-origin or non-browser; the restricted
	// mode must not bless it either.
	rec := req(http.MethodGet, "")
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got == "*" {
		t.Errorf("originless request got Access-Control-Allow-Origin = %q, want none", got)
	}
}

func TestCorsAllowlistPreservesExistingVary(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Header("Vary", "Accept-Encoding")
		c.Next()
	}, Cors("https://app.example"))
	router.GET("/resource", func(c *gin.Context) { c.Status(http.StatusOK) })

	for _, origin := range []string{"https://app.example", "https://other.example"} {
		r := httptest.NewRequest(http.MethodGet, "/resource", nil)
		r.Header.Set("Origin", origin)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		vary := strings.Join(rec.Header().Values("Vary"), ", ")
		if !strings.Contains(vary, "Accept-Encoding") || !strings.Contains(vary, "Origin") {
			t.Errorf("origin %q: Vary = %q, want Accept-Encoding and Origin", origin, vary)
		}
	}
}

func TestCors(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tt := range []struct {
		name       string
		method     string
		wantStatus int
		wantNext   bool
		wantBody   string
	}{
		{name: "preflight", method: http.MethodOptions, wantStatus: http.StatusNoContent},
		{name: "normal_request", method: http.MethodGet, wantStatus: http.StatusOK, wantNext: true, wantBody: "next handler"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			router := gin.New()
			router.Use(Cors())
			router.Any("/resource", func(c *gin.Context) {
				called = true
				c.String(http.StatusOK, "next handler")
			})

			request := httptest.NewRequest(tt.method, "/resource", nil)
			request.Header.Set("Origin", "https://client.example")
			if tt.method == http.MethodOptions {
				request.Header.Set("Access-Control-Request-Method", http.MethodGet)
				request.Header.Set("Access-Control-Request-Headers", "Authorization")
			}
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)

			if recorder.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", recorder.Code, tt.wantStatus)
			}
			if called != tt.wantNext {
				t.Errorf("next handler called = %t, want %t", called, tt.wantNext)
			}
			if got := recorder.Body.String(); got != tt.wantBody {
				t.Errorf("body = %q, want %q", got, tt.wantBody)
			}
			for header, want := range map[string]string{
				"Access-Control-Allow-Origin":   "*",
				"Access-Control-Allow-Methods":  "GET, POST, PUT, DELETE, OPTIONS",
				"Access-Control-Allow-Headers":  "Origin, Content-Type, Content-Length, Accept-Encoding, X-CSRF-Token, Authorization, X-Correlation-ID",
				"Access-Control-Expose-Headers": "X-Correlation-ID",
			} {
				if got := recorder.Header().Get(header); got != want {
					t.Errorf("%s = %q, want %q", header, got, want)
				}
			}
		})
	}
}
