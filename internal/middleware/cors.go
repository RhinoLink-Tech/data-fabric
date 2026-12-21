package middleware

import (
	"github.com/gin-gonic/gin"
)

// Cors cross-origin middleware. With no allowlist it keeps the historical
// wildcard behavior; an explicit allowlist restricts Access-Control-Allow-Origin
// to the configured origins instead (S7).
func Cors(allowedOrigins ...string) gin.HandlerFunc {
	return func(c *gin.Context) {
		origin := c.Request.Header.Get("Origin")
		switch {
		case len(allowedOrigins) == 0:
			c.Header("Access-Control-Allow-Origin", "*")
		case originAllowed(origin, allowedOrigins):
			// Echo the specific origin back rather than the wildcard, so the
			// header cannot bless any web page; Vary: Origin keeps shared caches
			// from serving one origin's response to another.
			c.Header("Access-Control-Allow-Origin", origin)
			c.Writer.Header().Add("Vary", "Origin")
		default:
			// A disallowed origin gets no allow header, so the browser refuses
			// to read the response; an originless request is same-origin or a
			// non-browser client and needs none.
			c.Writer.Header().Add("Vary", "Origin")
		}
		c.Header("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Origin, Content-Type, Content-Length, Accept-Encoding, X-CSRF-Token, Authorization, X-Correlation-ID")
		c.Header("Access-Control-Expose-Headers", "X-Correlation-ID")

		if c.Request.Method == "OPTIONS" {
			c.AbortWithStatus(204)
			return
		}

		c.Next()
	}
}

// originAllowed reports whether origin is on the configured allowlist.
func originAllowed(origin string, allowed []string) bool {
	for _, a := range allowed {
		if origin == a {
			return true
		}
	}
	return false
}
