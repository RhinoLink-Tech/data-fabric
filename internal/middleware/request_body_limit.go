package middleware

import (
	"bytes"
	"io"
	"net/http"

	"github.com/RhinoLink-Tech/data-fabric/pkg/response"
	"github.com/gin-gonic/gin"
)

const DefaultMaxRequestBodyBytes int64 = 1 << 20

// bufferedRequestBodyKey names the gin-context value an earlier middleware (the
// audit capture) sets when it has fully buffered the request body. RequestBodyLimit
// reuses that buffer instead of reading a second copy (sweep E5).
const bufferedRequestBodyKey = "sweep_buffered_request_body"

// SetBufferedRequestBody stashes a fully-buffered request body so a later
// body-limiting middleware can reuse it rather than reading the stream again.
func SetBufferedRequestBody(c *gin.Context, body []byte) {
	c.Set(bufferedRequestBodyKey, body)
}

// BufferedRequestBody returns a request body previously stashed by
// SetBufferedRequestBody, if any.
func BufferedRequestBody(c *gin.Context) ([]byte, bool) {
	v, ok := c.Get(bufferedRequestBodyKey)
	b, ok := v.([]byte)
	return b, ok
}

// RequestBodyLimit buffers only the small JSON request bodies required by
// these API handlers so oversized payloads can receive a stable 413 response.
// It is attached to individual JSON routes; GET batch continuations and
// response streaming are left untouched.
func RequestBodyLimit(maxBytes int64) gin.HandlerFunc {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxRequestBodyBytes
	}

	return func(c *gin.Context) {
		request := c.Request
		if request.Method == http.MethodGet || request.Method == http.MethodHead ||
			request.Body == nil || request.Body == http.NoBody || request.ContentLength == 0 {
			c.Next()
			return
		}

		// Sweep E5: an earlier middleware (audit capture) may already have
		// buffered the whole body and stashed it; reuse that buffer rather
		// than reading and copying the stream a second time.
		if body, ok := BufferedRequestBody(c); ok && int64(len(body)) <= maxBytes {
			_ = request.Body.Close()
			request.Body = io.NopCloser(bytes.NewReader(body))
			request.ContentLength = int64(len(body))
			c.Next()
			return
		}

		if request.ContentLength > maxBytes {
			_ = request.Body.Close()
			writeRequestTooLarge(c)
			return
		}

		body, err := io.ReadAll(io.LimitReader(request.Body, maxBytes+1))
		if err != nil {
			_ = request.Body.Close()
			c.AbortWithStatusJSON(http.StatusBadRequest, response.ErrorResponse(
				"INVALID_REQUEST",
				"Unable to read request body",
				"",
				requestCorrelationID(c),
			))
			return
		}
		_ = request.Body.Close()

		if int64(len(body)) > maxBytes {
			writeRequestTooLarge(c)
			return
		}

		request.Body = io.NopCloser(bytes.NewReader(body))
		request.ContentLength = int64(len(body))
		c.Next()
	}
}

func writeRequestTooLarge(c *gin.Context) {
	c.AbortWithStatusJSON(http.StatusRequestEntityTooLarge, response.ErrorResponse(
		"REQUEST_TOO_LARGE",
		"Request body exceeds the configured maximum size",
		"",
		requestCorrelationID(c),
	))
}

func requestCorrelationID(c *gin.Context) string {
	correlationID, _ := c.Get(CorrelationIDKey)
	id, _ := correlationID.(string)
	return id
}
