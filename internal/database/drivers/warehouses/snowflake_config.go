package warehouses

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"

	"github.com/snowflakedb/gosnowflake"
)

// SnowflakeConfig holds Snowflake connection configuration
type SnowflakeConfig struct {
	// Required fields
	Account   string // Account identifier (e.g., xy12345.us-east-1)
	User      string // Username
	Password  string // Password
	Database  string // Database name
	Schema    string // Schema name (optional, defaults to "public")
	Warehouse string // Warehouse name (optional)

	// Optional fields
	Role     string // Role name (optional)
	Region   string // Region (optional, parsed from account if not provided)
	Host     string // Host (optional, defaults to <account>.snowflakecomputing.com)
	Port     int    // Port (optional, defaults to 443)
	Protocol string // Protocol (optional, defaults to "https")

	// Connection settings
	LoginTimeout    time.Duration // Login timeout
	RequestTimeout  time.Duration // Request timeout
	MaxRetryBackoff time.Duration // Maximum backoff time for retries

	// Session parameters
	ClientSessionKeepAlive bool // Keep session alive
}

// DefaultSnowflakeConfig returns default configuration
func DefaultSnowflakeConfig() *SnowflakeConfig {
	return &SnowflakeConfig{
		Schema:                 "public",
		Port:                   443,
		Protocol:               "https",
		LoginTimeout:           30 * time.Second,
		RequestTimeout:         30 * time.Second,
		MaxRetryBackoff:        30 * time.Second,
		ClientSessionKeepAlive: true,
	}
}

// BuildDSN builds a Snowflake DSN from configuration
func (c *SnowflakeConfig) BuildDSN() (string, error) {
	if c.Account == "" {
		return "", fmt.Errorf("account is required")
	}
	if c.User == "" {
		return "", fmt.Errorf("user is required")
	}
	if c.Password == "" {
		return "", fmt.Errorf("password is required")
	}

	// Determine host
	host := c.Host
	if host == "" {
		// Account may contain region (e.g., xy12345.us-east-1)
		if strings.Contains(c.Account, ".") {
			// Account already includes region
			host = fmt.Sprintf("%s.snowflakecomputing.com", c.Account)
		} else if c.Region != "" {
			host = fmt.Sprintf("%s.%s.snowflakecomputing.com", c.Account, c.Region)
		} else {
			host = fmt.Sprintf("%s.snowflakecomputing.com", c.Account)
		}
	}

	// Build DSN using gosnowflake format
	// Format: user:password@account/database/schema?warehouse=warehouse&role=role
	sfConfig := &gosnowflake.Config{
		Account:        c.Account,
		User:           c.User,
		Password:       c.Password,
		Database:       c.Database,
		Schema:         c.Schema,
		Warehouse:      c.Warehouse,
		Role:           c.Role,
		Host:           host,
		Port:           c.Port,
		Protocol:       c.Protocol,
		LoginTimeout:   c.LoginTimeout,
		RequestTimeout: c.RequestTimeout,
	}

	// Use gosnowflake's built-in DSN construction
	dsn, err := gosnowflake.DSN(sfConfig)
	if err != nil {
		return "", fmt.Errorf("failed to build DSN: %w", err)
	}

	return dsn, nil
}

// BuildDSNFromModelConfig builds Snowflake config from model.DataSourceConfig
func BuildDSNFromModelConfig(config *model.DataSourceConfig) (*SnowflakeConfig, error) {
	sfConfig := DefaultSnowflakeConfig()

	// Extract account from host or use a dedicated field
	sfConfig.Account = config.Host

	// Parse account to extract region if needed
	if strings.Contains(config.Host, ".") {
		parts := strings.Split(config.Host, ".")
		if len(parts) >= 2 {
			sfConfig.Account = parts[0]
			sfConfig.Region = parts[1]
		}
	}

	sfConfig.User = config.Username
	sfConfig.Password = config.Password
	sfConfig.Database = config.Database

	// Schema can be in additional props
	if schema, ok := config.AdditionalProps["schema"].(string); ok {
		sfConfig.Schema = schema
	}

	if warehouse, ok := config.AdditionalProps["warehouse"].(string); ok {
		sfConfig.Warehouse = warehouse
	}

	if role, ok := config.AdditionalProps["role"].(string); ok {
		sfConfig.Role = role
	}

	return sfConfig, nil
}

// ValidateConfig validates Snowflake configuration
func (c *SnowflakeConfig) ValidateConfig() error {
	if c.Account == "" {
		return fmt.Errorf("account is required")
	}
	if c.User == "" {
		return fmt.Errorf("user is required")
	}
	if c.Password == "" {
		return fmt.Errorf("password is required")
	}
	if c.Database == "" {
		return fmt.Errorf("database is required")
	}

	// Validate account format
	if strings.Contains(c.Account, "-") {
		return fmt.Errorf("account should not contain hyphens")
	}

	return nil
}

// ParseConnectionString parses a Snowflake connection string
func ParseConnectionString(connStr string) (*SnowflakeConfig, error) {
	config := DefaultSnowflakeConfig()

	// Parse URL format: snowflake://user:password@account/database/schema?params
	if strings.HasPrefix(connStr, "snowflake://") {
		u, err := url.Parse(connStr)
		if err != nil {
			return nil, fmt.Errorf("failed to parse connection string: %w", err)
		}

		// Extract user:password
		if u.User != nil {
			config.User = u.User.Username()
			if pwd, ok := u.User.Password(); ok {
				config.Password = pwd
			}
		}

		// Extract account from host
		config.Account = u.Hostname()
		if strings.Contains(config.Account, ".") {
			parts := strings.Split(config.Account, ".")
			config.Account = parts[0]
		}

		// Extract database/schema from path
		path := strings.TrimPrefix(u.Path, "/")
		parts := strings.Split(path, "/")
		if len(parts) > 0 {
			config.Database = parts[0]
		}
		if len(parts) > 1 {
			config.Schema = parts[1]
		}

		// Parse query parameters
		query := u.Query()
		if warehouse := query.Get("warehouse"); warehouse != "" {
			config.Warehouse = warehouse
		}
		if role := query.Get("role"); role != "" {
			config.Role = role
		}
		if schema := query.Get("schema"); schema != "" {
			config.Schema = schema
		}

		return config, nil
	}

	return nil, fmt.Errorf("invalid connection string format, expected snowflake://...")
}

// ValidateWarehouseSize validates Snowflake warehouse size
func ValidateWarehouseSize(size string) bool {
	validSizes := map[string]bool{
		"XSMALL": true, "SMALL": true, "MEDIUM": true, "LARGE": true,
		"XLARGE": true, "XXLARGE": true, "XXXLARGE": true, "XXXXLARGE": true,
	}
	return validSizes[strings.ToUpper(size)]
}

// GetSessionParameters returns recommended session parameters
func (c *SnowflakeConfig) GetSessionParameters() map[string]string {
	params := map[string]string{
		"CLIENT_SESSION_KEEP_ALIVE":             "true",
		"CLIENT_RESULT_PREFETCH_THREADS":        "4",
		"CLIENT_RESULT_COLUMN_CASE_INSENSITIVE": "true",
	}

	// Add JSON tuning parameters
	params["CLIENT_RESULT_PREFETCH_THREADS"] = "4"

	return params
}
