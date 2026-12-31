package config

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/spf13/viper"
)

type Config struct {
	Server             ServerConfig                      `mapstructure:"server"`
	Database           DatabaseConfig                    `mapstructure:"database"`
	Security           SecurityConfig                    `mapstructure:"security"`
	Logging            LoggingConfig                     `mapstructure:"logging"`
	Query              QueryConfig                       `mapstructure:"query"`
	Routing            RoutingConfig                     `mapstructure:"routing"`
	MCP                MCPConfig                         `mapstructure:"mcp"`
	SQLTranslation     SQLTranslationConfig              `mapstructure:"sql_translation"`
	TableAuthorization security.TableAuthorizationConfig `mapstructure:"table_authorization"`
	Audit              AuditConfig                       `mapstructure:"audit"`
	CORS               CORSConfig                        `mapstructure:"cors"`
}

// CORSConfig configures cross-origin handling for the HTTP API.
type CORSConfig struct {
	// AllowedOrigins restricts Access-Control-Allow-Origin to an exact list
	// instead of the historical wildcard. An empty list keeps the wildcard
	// behavior so existing deployments are unaffected (S7).
	AllowedOrigins []string `mapstructure:"allowed_origins"`
}

type RoutingConfig struct {
	DeploymentID        string `mapstructure:"deployment_id"`
	OwnerSlot           string `mapstructure:"owner_slot"`
	PolicyRevision      string `mapstructure:"policy_revision"`
	Enabled             bool   `mapstructure:"enabled"`
	DrainTimeoutSeconds int    `mapstructure:"drain_timeout_seconds"`
}

const defaultDrainTimeoutSeconds = 120

func (c RoutingConfig) DrainTimeout() time.Duration {
	if c.DrainTimeoutSeconds == 0 {
		return defaultDrainTimeoutSeconds * time.Second
	}
	return time.Duration(c.DrainTimeoutSeconds) * time.Second
}

type AuditConfig struct {
	Enabled       bool `mapstructure:"enabled"`
	RetentionDays int  `mapstructure:"retention_days"`
	AsyncEnabled  bool `mapstructure:"async_enabled"`
	// FingerprintSecret keys the HMAC digests written into audit_events. It is
	// separate from the JWT secret so rotating/regenerating one does not
	// invalidate the other's stored material. An empty value falls back to the
	// historical behavior of reusing the JWT secret so digest values stay
	// stable for existing deployments on upgrade (S3).
	FingerprintSecret string `mapstructure:"fingerprint_secret"`
}

type ServerConfig struct {
	Port                string        `mapstructure:"port"`
	Mode                string        `mapstructure:"mode"`
	Host                string        `mapstructure:"host"`
	ReadHeaderTimeout   time.Duration `mapstructure:"read_header_timeout"`
	ReadTimeout         time.Duration `mapstructure:"read_timeout"`
	WriteTimeout        time.Duration `mapstructure:"write_timeout"`
	IdleTimeout         time.Duration `mapstructure:"idle_timeout"`
	MaxRequestBodyBytes int64         `mapstructure:"max_request_body_bytes"`
}

type DatabaseConfig struct {
	Driver     string `mapstructure:"driver"`
	SQLitePath string `mapstructure:"sqlite_path"`
	Host       string `mapstructure:"host"`
	Port       string `mapstructure:"port"`
	Database   string `mapstructure:"database"`
	Username   string `mapstructure:"username"`
	Password   string `mapstructure:"password"`
	SSL        string `mapstructure:"ssl"`
}

type SecurityConfig struct {
	EnableAccessApprovals bool          `mapstructure:"enable_access_approvals"`
	JWTSecret             string        `mapstructure:"jwt_secret"`
	JWTExpiration         time.Duration `mapstructure:"jwt_expiration"`
	LocalJWTRequireRealm  bool          `mapstructure:"local_jwt_require_realm"`
	RateLimitPerMinute    int           `mapstructure:"rate_limit_per_minute"`
	RateLimitBurst        int           `mapstructure:"rate_limit_burst"`
	EnableAuth            bool          `mapstructure:"enable_auth"`
	EnableRateLimit       bool          `mapstructure:"enable_rate_limit"`
	// EnforceReadOnly opens database sessions read-only where the engine
	// supports it (#20). It cannot be disabled in release mode.
	EnforceReadOnly bool `mapstructure:"enforce_read_only"`
}

type LoggingConfig struct {
	Level  string `mapstructure:"level"`
	Format string `mapstructure:"format"`
}

func Load() (*Config, error) {
	viper.SetConfigName("config")
	viper.SetConfigType("yaml")
	viper.AddConfigPath("./configs")
	viper.AddConfigPath(".")

	// Set default values
	setDefaults()

	// Environment variables follow the config path: uppercase each path
	// segment and replace dots with underscores (server.read_timeout becomes
	// SERVER_READ_TIMEOUT). Keep the historical DATABASE_NAME and JWT_SECRET
	// spellings as aliases for their canonical keys.
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	viper.AutomaticEnv()
	_ = viper.BindEnv("query.max_concurrent_queries", "QUERY_MAX_CONCURRENT_QUERIES")
	_ = viper.BindEnv("query.max_concurrent_queries_per_tenant", "QUERY_MAX_CONCURRENT_QUERIES_PER_TENANT")
	_ = viper.BindEnv("query.max_concurrent_streams_per_tenant", "QUERY_MAX_CONCURRENT_STREAMS_PER_TENANT")
	_ = viper.BindEnv("query.rate_limit_per_minute_per_tenant", "QUERY_RATE_LIMIT_PER_MINUTE_PER_TENANT")
	_ = viper.BindEnv("query.rate_limit_burst_per_tenant", "QUERY_RATE_LIMIT_BURST_PER_TENANT")
	_ = viper.BindEnv("database.driver", "DATABASE_DRIVER")
	_ = viper.BindEnv("database.sqlite_path", "DATABASE_SQLITE_PATH")
	_ = viper.BindEnv("database.database", "DATABASE_DATABASE", "DATABASE_NAME")
	_ = viper.BindEnv("database.username", "DATABASE_USERNAME")
	_ = viper.BindEnv("database.password", "DATABASE_PASSWORD")
	_ = viper.BindEnv("security.jwt_secret", "SECURITY_JWT_SECRET", "JWT_SECRET")

	// Read config file
	if err := viper.ReadInConfig(); err != nil {
		if _, ok := err.(viper.ConfigFileNotFoundError); ok {
			// Config file not found, use defaults and environment.
			//
			// stderr, never stdout: in MCP stdio mode stdout carries one protocol
			// frame after another and nothing else, so a prose line written there is
			// a frame the client cannot decode (#535).
			fmt.Fprintln(os.Stderr, "Config file not found, using defaults and environment variables")
		} else {
			return nil, fmt.Errorf("error reading config file: %w", err)
		}
	}
	legacyQueryLimitEnv, legacyQueryLimitEnvSet := os.LookupEnv("QUERY_MAX_CONCURRENT_STREAMS_PER_TENANT")
	_, canonicalQueryLimitEnvSet := os.LookupEnv("QUERY_MAX_CONCURRENT_QUERIES_PER_TENANT")
	if !viper.InConfig("query.max_concurrent_queries_per_tenant") && !canonicalQueryLimitEnvSet &&
		(viper.InConfig("query.max_concurrent_streams_per_tenant") || (legacyQueryLimitEnvSet && strings.TrimSpace(legacyQueryLimitEnv) != "")) {
		viper.Set("query.max_concurrent_queries_per_tenant", viper.GetInt("query.max_concurrent_streams_per_tenant"))
	}

	var config Config
	if err := viper.Unmarshal(&config); err != nil {
		return nil, fmt.Errorf("error unmarshaling config: %w", err)
	}
	return &config, nil
}

func setDefaults() {
	// Server defaults
	viper.SetDefault("server.port", "8080")
	viper.SetDefault("server.mode", "debug")
	viper.SetDefault("server.host", "0.0.0.0")
	viper.SetDefault("server.read_header_timeout", 10*time.Second)
	viper.SetDefault("server.read_timeout", 30*time.Second)
	// Fetch queries may run for up to 30 minutes; leave room for response
	// encoding and writing the final batch.
	viper.SetDefault("server.write_timeout", 31*time.Minute)
	viper.SetDefault("server.idle_timeout", 120*time.Second)
	viper.SetDefault("server.max_request_body_bytes", int64(1<<20))

	// Database defaults
	viper.SetDefault("database.host", "localhost")
	viper.SetDefault("database.port", "3306")
	viper.SetDefault("database.database", "gateway_db")
	viper.SetDefault("database.username", "gateway_user")
	viper.SetDefault("database.ssl", "false")

	// Security defaults
	// jwt_secret has no default on purpose: ValidateSecurity rejects an
	// empty or placeholder secret whenever authentication is enabled.
	viper.SetDefault("security.jwt_expiration", "24h")
	viper.SetDefault("security.rate_limit_per_minute", 60)
	viper.SetDefault("security.rate_limit_burst", 10)
	viper.SetDefault("security.enable_auth", true)
	viper.SetDefault("security.enable_access_approvals", false)
	viper.SetDefault("security.enable_rate_limit", true)
	viper.SetDefault("security.enforce_read_only", true)
	viper.SetDefault("security.local_jwt_require_realm", false)
	viper.SetDefault("cors.allowed_origins", []string{})

	// Audit events are persisted in the metadata database by default.
	viper.SetDefault("audit.enabled", true)
	viper.SetDefault("audit.async_enabled", false)
	viper.SetDefault("audit.fingerprint_secret", "")
	viper.SetDefault("audit.retention_days", 90)

	// Logging defaults
	viper.SetDefault("logging.level", "info")
	viper.SetDefault("logging.format", "json")

	// Query defaults
	viper.SetDefault("query.prefer_streaming", true)
	viper.SetDefault("query.session_ttl_seconds", maxQuerySessionTTLSeconds)
	viper.SetDefault("query.execution_mode", "auto") // auto, streaming, pagination
	viper.SetDefault("query.max_concurrent_queries", 4)
	viper.SetDefault("query.max_concurrent_queries_per_tenant", 2)
	viper.SetDefault("query.max_concurrent_streams_per_tenant", 2)
	viper.SetDefault("query.rate_limit_per_minute_per_tenant", 120)
	viper.SetDefault("query.rate_limit_burst_per_tenant", 20)
	viper.SetDefault("query.max_result_rows", 100000)
	viper.SetDefault("query.max_result_bytes", 64<<20)
	viper.SetDefault("query.max_duration_seconds", 300)
	viper.SetDefault("routing.enabled", false)
	viper.SetDefault("routing.deployment_id", "")
	viper.SetDefault("routing.owner_slot", "")
	viper.SetDefault("routing.policy_revision", "")
	viper.SetDefault("routing.drain_timeout_seconds", defaultDrainTimeoutSeconds)

	// SQL translation runtime limits and process configuration.
	viper.SetDefault("sql_translation.enabled", true)
	viper.SetDefault("sql_translation.timeout", 5*time.Second)
	viper.SetDefault("sql_translation.max_concurrent", 4)
	viper.SetDefault("sql_translation.max_sql_bytes", int64(1<<20))
	viper.SetDefault("sql_translation.max_output_bytes", int64(1<<20))
	viper.SetDefault("sql_translation.python_path", "python3")
	viper.SetDefault("sql_translation.script_path", "./scripts/sql_translate.py")
	viper.SetDefault("sql_translation.python_module_path", "/opt/data-fabric/python")
	// MCP defaults to local stdio. Remote Streamable HTTP listens on loopback unless direct TLS is configured.
	viper.SetDefault("mcp.auth_mode", MCPAuthModeLocalJWT)
	viper.SetDefault("mcp.grant_directory_file", "")
	viper.SetDefault("mcp.oidc_issuer", "")
	viper.SetDefault("mcp.oidc_audience", "")
	viper.SetDefault("mcp.oidc_legacy_audience", "")
	viper.SetDefault("mcp.oidc_required_scopes", "data-fabric.query")
	viper.SetDefault("mcp.oidc_scope_claim", "scope")
	viper.SetDefault("mcp.oidc_tenant_claim", "tenant")
	viper.SetDefault("mcp.oidc_roles_claim", "roles")
	viper.SetDefault("mcp.oidc_username_claim", "preferred_username")
	viper.SetDefault("mcp.oidc_jwks_refresh_interval", 5*time.Minute)
	viper.SetDefault("mcp.enabled", false)
	viper.SetDefault("mcp.transport", "stdio")
	viper.SetDefault("mcp.address", "127.0.0.1:8081")
	viper.SetDefault("mcp.max_concurrent_requests", 64)
	viper.SetDefault("mcp.routed_session_ttl_seconds", defaultRoutedSessionTTLSeconds)
	viper.SetDefault("mcp.max_routed_sessions", defaultMaxRoutedSessions)
	viper.SetDefault("mcp.tls_cert_file", "")
	viper.SetDefault("mcp.tls_key_file", "")
}

type SQLTranslationConfig struct {
	Enabled          bool          `mapstructure:"enabled"`
	Timeout          time.Duration `mapstructure:"timeout"`
	MaxConcurrent    int           `mapstructure:"max_concurrent"`
	MaxSQLBytes      int64         `mapstructure:"max_sql_bytes"`
	MaxOutputBytes   int64         `mapstructure:"max_output_bytes"`
	PythonPath       string        `mapstructure:"python_path"`
	ScriptPath       string        `mapstructure:"script_path"`
	PythonModulePath string        `mapstructure:"python_module_path"`
}

type MCPConfig struct {
	GrantDirectoryFile      string `mapstructure:"grant_directory_file"`
	Enabled                 bool   `mapstructure:"enabled"`
	Transport               string `mapstructure:"transport"`
	Address                 string `mapstructure:"address"`
	RoutedSessionTTLSeconds int    `mapstructure:"routed_session_ttl_seconds"`
	MaxRoutedSessions       int    `mapstructure:"max_routed_sessions"`
	TLSCertFile             string `mapstructure:"tls_cert_file"`
	TLSKeyFile              string `mapstructure:"tls_key_file"`
	// MaxConcurrentRequests caps in-flight requests on the remote MCP
	// entrance; 0 falls back to the code default.
	MaxConcurrentRequests   int           `mapstructure:"max_concurrent_requests"`
	AuthMode                string        `mapstructure:"auth_mode"`
	OIDCIssuer              string        `mapstructure:"oidc_issuer"`
	OIDCAudience            string        `mapstructure:"oidc_audience"`
	OIDCLegacyAudience      string        `mapstructure:"oidc_legacy_audience"`
	OIDCRequiredScopes      string        `mapstructure:"oidc_required_scopes"`
	OIDCScopeClaim          string        `mapstructure:"oidc_scope_claim"`
	OIDCTenantClaim         string        `mapstructure:"oidc_tenant_claim"`
	OIDCRolesClaim          string        `mapstructure:"oidc_roles_claim"`
	OIDCUsernameClaim       string        `mapstructure:"oidc_username_claim"`
	OIDCJWKSRefreshInterval time.Duration `mapstructure:"oidc_jwks_refresh_interval"`
}

const maxQuerySessionTTLSeconds = 30 * 60

// QueryConfig holds settings related to query execution
type QueryConfig struct {
	SessionTTLSeconds             int    `mapstructure:"session_ttl_seconds"`
	PreferStreaming               bool   `mapstructure:"prefer_streaming"`
	ExecutionMode                 string `mapstructure:"execution_mode"`
	MaxConcurrentQueries          int    `mapstructure:"max_concurrent_queries"`
	MaxConcurrentQueriesPerTenant int    `mapstructure:"max_concurrent_queries_per_tenant"`
	MaxConcurrentStreamsPerTenant int    `mapstructure:"max_concurrent_streams_per_tenant"` // deprecated compatibility alias
	RateLimitPerMinutePerTenant   int    `mapstructure:"rate_limit_per_minute_per_tenant"`
	RateLimitBurstPerTenant       int    `mapstructure:"rate_limit_burst_per_tenant"`
	MaxResultRows                 int64  `mapstructure:"max_result_rows"`
	MaxResultBytes                int64  `mapstructure:"max_result_bytes"`
	MaxDurationSeconds            int    `mapstructure:"max_duration_seconds"`
}
