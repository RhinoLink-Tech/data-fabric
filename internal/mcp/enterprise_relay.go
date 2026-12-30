package mcp

import (
	"bytes"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/middleware"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

// NewEnterpriseRelay fronts two synthetic subjects on the isolated pilot.
// The normal destination is fixed in code and is never a failure fallback.
func NewEnterpriseRelay(opts EnterpriseRouteOptions, verifier *security.OIDCTokenValidator, metadata *ProtectedResourceMetadata) (http.Handler, error) {
	return newEnterpriseRelay(opts, verifier, metadata, ordinaryGateway())
}

func newEnterpriseRelay(opts EnterpriseRouteOptions, verifier *security.OIDCTokenValidator, metadata *ProtectedResourceMetadata, ordinary http.Handler) (http.Handler, error) {
	return buildEnterpriseRelay(opts, verifier, metadata, ordinary, nil, false)
}

func buildEnterpriseRelay(opts EnterpriseRouteOptions, verifier *security.OIDCTokenValidator, metadata *ProtectedResourceMetadata, ordinary http.Handler, demo *demoService, enableViews bool) (http.Handler, error) {
	if metadata == nil || opts.Issuer != metadata.issuer || len(opts.Subjects) != 2 {
		return nil, errors.New("pilot requires matching OAuth metadata and exactly two subjects")
	}
	route, err := NewEnterpriseRoute(opts, verifier)
	if err != nil {
		return nil, err
	}
	handler := route(ordinary)
	if demo != nil || enableViews {
		handler = permissionRelay(handler, verifier, opts.Issuer, demo, enableViews)
	}
	// The transport peer is nginx, not an individual user. Do not derive
	// identities or rate buckets from forwarded request headers.
	rate := middleware.NewRateLimiter(middleware.RateLimiterConfig{RPM: 1200, Burst: 120})
	return metadata.Wrap(withRemoteLimits(rate, RemoteLimits{MaxBodyBytes: 64 << 10, MaxConcurrent: 64},
		relayRequest(handler))), nil
}

func ordinaryGateway() *httputil.ReverseProxy {
	proxy := enterpriseProxy(&url.URL{Scheme: "http", Host: "gateway:8082", Path: "/mcp"})
	// Check the resolved address immediately before connect. Docker service
	// DNS must never cause a public or loopback plaintext connection.
	dialer := net.Dialer{Timeout: 5 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		dst, err := netip.ParseAddrPort(address)
		if err != nil || !dst.Addr().IsPrivate() || dst.Port() != 8082 {
			return errors.New("unexpected gateway address")
		}
		return nil
	}}
	proxy.Transport.(*http.Transport).DialContext = dialer.DialContext
	return proxy
}

// Both destinations accept only unambiguous MCP envelopes. Read the bounded
// request before forwarding so an oversized chunked POST cannot partially run.
// Responses remain streaming, and the incoming context cancels outbound work.
func relayRequest(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost && r.Method != http.MethodGet && r.Method != http.MethodDelete {
			w.Header().Set("Allow", "GET, POST, DELETE")
			writeRemoteError(w, http.StatusMethodNotAllowed, "method_not_allowed", "MCP method is not supported")
			return
		}
		ids := r.Header.Values("Mcp-Session-Id")
		if r.URL.Path != "/mcp" || r.URL.RawPath != "" || r.URL.RawQuery != "" || r.URL.ForceQuery ||
			r.Header.Get("Upgrade") != "" || len(r.Trailer) > 0 || len(ids) > 1 ||
			(len(ids) == 1 && (ids[0] == "" || strings.ContainsAny(ids[0], ", \t"))) {
			writeRemoteError(w, http.StatusBadRequest, "invalid_request", "invalid MCP request")
			return
		}
		data, err := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeRemoteError(w, http.StatusRequestEntityTooLarge, "request_too_large", "MCP request exceeds the body limit")
			} else {
				writeRemoteError(w, http.StatusBadRequest, "invalid_request", "invalid MCP body")
			}
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
		r.ContentLength = int64(len(data))
		r.TransferEncoding = nil
		next.ServeHTTP(w, r)
	})
}
