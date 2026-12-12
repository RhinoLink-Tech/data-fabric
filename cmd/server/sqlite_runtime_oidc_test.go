//go:build datafabric_sqlite && cgo

package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/golang-jwt/jwt/v5"
)

// sqliteOIDCTestCertificate creates a short-lived test-only trust root and leaf.
// The fixture stays on loopback and does not use or alter host certificates.
func sqliteOIDCTestCertificate(t *testing.T) (tls.Certificate, string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
		BasicConstraintsValid: true, IsCA: true,
		KeyUsage:    x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:    []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	certPath, keyPath := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err = os.WriteFile(certPath, certPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	return cert, certPath, keyPath
}

// TestSQLiteRuntimeOIDC validates the actual SQLite-backed processes with a
// synthetic issuer and SDK. It does not validate a third-party OAuth client or
// enable the experimental SQLite profile in release mode.
func TestSQLiteRuntimeOIDC(t *testing.T) {
	port := setupSQLiteRuntimeSource(t)
	if os.Getenv("DF_SQLITE_RUNTIME_IMAGE") != "" {
		t.Fatal("OIDC process acceptance requires the isolated source runtime")
	}
	parserPath := os.Getenv("DF_SQLITE_RUNTIME_SQLGLOT")
	if parserPath == "" {
		t.Fatal("isolated SQLGlot dependency path required")
	}

	signingKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	otherSigningKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	issuerCert, issuerCertPath, _ := sqliteOIDCTestCertificate(t)
	var issuer *httptest.Server
	issuer = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer.URL, "jwks_uri": issuer.URL + "/jwks"})
		case "/jwks":
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &signingKey.PublicKey, KeyID: "fixture", Algorithm: "RS256", Use: "sig"}}})
		default:
			http.NotFound(w, r)
		}
	}))
	issuer.TLS = &tls.Config{Certificates: []tls.Certificate{issuerCert}, MinVersion: tls.VersionTLS12}
	issuer.StartTLS()
	t.Cleanup(issuer.Close)
	_, mcpCertPath, mcpKeyPath := sqliteOIDCTestCertificate(t)

	makeToken := func(subject, tenant string, mutate func(jwt.MapClaims), key *rsa.PrivateKey) string {
		t.Helper()
		now := time.Now()
		claims := jwt.MapClaims{
			"iss": issuer.URL, "sub": subject, "aud": "data-fabric-mcp",
			"scope": "data-fabric.query", "tenant": tenant, "roles": []string{"user"},
			"preferred_username": subject, "iat": now.Unix(), "exp": now.Add(15 * time.Minute).Unix(),
		}
		if mutate != nil {
			mutate(claims)
		}
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		token.Header["kid"] = "fixture"
		signed, signErr := token.SignedString(key)
		if signErr != nil {
			t.Fatal(signErr)
		}
		return signed
	}
	alice := makeToken("alice", "team-a", nil, signingKey)
	foreign := makeToken("bob", "team-b", nil, signingKey)
	jwtSecret := "sqlite-oidc-synthetic-secret-0123456789abcdef"
	restToken, err := security.NewJWTManager(jwtSecret, time.Hour).GenerateToken("alice", "team-a", "alice", []string{"user"})
	if err != nil {
		t.Fatal(err)
	}
	key := make([]byte, 32)
	if _, err = rand.Read(key); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(map[string]string{"fixture": base64.StdEncoding.EncodeToString(key)})
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "metadata.sqlite")
	restAddress, mcpAddress := freeSQLiteRuntimeAddress(t), freeSQLiteRuntimeAddress(t)
	startSQLiteRuntime(t, dbPath, restAddress, jwtSecret, string(encoded), parserPath, false)
	status, created := sqliteREST(t, "POST", "http://"+restAddress+"/api/v1/datasources", restToken, map[string]any{
		"name": "oidc-orders", "type": "postgresql", "config": map[string]any{
			"host": "127.0.0.1", "port": port, "database": "df_fixture", "username": "df_runtime_reader", "password": sqliteRuntimePassword, "ssl": false,
		},
	})
	if status != http.StatusCreated && status != http.StatusOK {
		t.Fatalf("synthetic source creation status %d", status)
	}
	data, ok := created["data"].(map[string]any)
	if !ok {
		t.Fatal("source response missing")
	}
	sourceID, ok := data["id"].(string)
	if !ok || sourceID == "" {
		t.Fatal("source ID missing")
	}
	overrides := []string{
		"MCP_AUTH_MODE=oidc", "MCP_OIDC_ISSUER=" + issuer.URL, "MCP_OIDC_AUDIENCE=data-fabric-mcp",
		"MCP_OIDC_REQUIRED_SCOPES=data-fabric.query", "MCP_OIDC_SCOPE_CLAIM=scope",
		"SECURITY_RATE_LIMIT_PER_MINUTE=600", "SECURITY_RATE_LIMIT_BURST=120",
		"QUERY_RATE_LIMIT_PER_MINUTE_PER_TENANT=600", "QUERY_RATE_LIMIT_BURST_PER_TENANT=120",
		"MCP_OIDC_TENANT_CLAIM=tenant", "MCP_OIDC_ROLES_CLAIM=roles", "MCP_OIDC_USERNAME_CLAIM=preferred_username",
		"MCP_TLS_CERT_FILE=" + mcpCertPath, "MCP_TLS_KEY_FILE=" + mcpKeyPath, "SSL_CERT_FILE=" + issuerCertPath,
	}
	process := startSQLiteRuntime(t, dbPath, mcpAddress, jwtSecret, string(encoded), parserPath, true, overrides...)
	endpoint := "https://" + mcpAddress + "/mcp"

	certPEM, err := os.ReadFile(mcpCertPath)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certPEM) {
		t.Fatal("invalid MCP test certificate")
	}
	httpClient := &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}}
	defer httpClient.CloseIdleConnections()
	for _, test := range []struct{ name, token string }{
		{"missing", ""},
		{"wrong audience", makeToken("alice", "team-a", func(c jwt.MapClaims) { c["aud"] = "wrong" }, signingKey)},
		{"missing scope", makeToken("alice", "team-a", func(c jwt.MapClaims) { c["scope"] = "openid" }, signingKey)},
		{"wrong issuer", makeToken("alice", "team-a", func(c jwt.MapClaims) { c["iss"] = "https://wrong.invalid" }, signingKey)},
		{"expired", makeToken("alice", "team-a", func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() }, signingKey)},
		{"wrong signature", makeToken("alice", "team-a", nil, otherSigningKey)},
	} {
		t.Run("reject/"+test.name, func(t *testing.T) {
			body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"synthetic","version":"1"}}}`
			request, reqErr := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(body))
			if reqErr != nil {
				t.Fatal(reqErr)
			}
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Accept", "application/json, text/event-stream")
			if test.token != "" {
				request.Header.Set("Authorization", "Bearer "+test.token)
			}
			response, requestErr := httpClient.Do(request)
			if requestErr != nil {
				t.Fatalf("OIDC initialize request: %v", requestErr)
			}
			response.Body.Close()
			if response.StatusCode != http.StatusUnauthorized {
				t.Fatalf("invalid token returned status %d", response.StatusCode)
			}
		})
	}
	query := map[string]any{"datasource_id": sourceID, "sql": "SELECT count(*) AS total FROM public.df_runtime_orders", "execution_mode": "pagination"}
	checkAuthorized := func() {
		t.Helper()
		client := sqliteComposeMCP(t, endpoint, alice, mcpCertPath)
		defer client.Close()
		result, failed := sqliteMCPCall(t, client, "execute_sql_query", query)
		if failed {
			t.Fatal("OIDC authorized query failed")
		}
		rows, ok := result["entries"].([]any)
		if !ok || len(rows) != 1 {
			t.Fatal("OIDC result rows missing")
		}
		row, ok := rows[0].([]any)
		if !ok || len(row) != 1 || row[0] != float64(3) {
			t.Fatal("OIDC result count incorrect")
		}
		raw, _ := json.Marshal(result)
		if bytes.Contains(raw, []byte(sqliteRuntimePassword)) {
			t.Fatal("OIDC result exposed source credentials")
		}
	}
	checkAuthorized()
	foreignClient := sqliteComposeMCP(t, endpoint, foreign, mcpCertPath)
	_, denied := sqliteMCPCall(t, foreignClient, "execute_sql_query", query)
	foreignClient.Close()
	if !denied {
		t.Fatal("OIDC foreign tenant was allowed to query")
	}
	process.stop()
	startSQLiteRuntime(t, dbPath, mcpAddress, jwtSecret, string(encoded), parserPath, true, overrides...)
	checkAuthorized()
	t.Log("OIDC/TLS SQLite runtime: authorized query, six authentication denials, tenant denial and restart passed")
}
