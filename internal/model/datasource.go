package model

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

type DatabaseType string

// SQLite does not support MySQL ENUM syntax. Preserve the allowed values as a
// CHECK constraint for the opt-in SQLite metadata backend; other dialects keep
// the original GORM field type unchanged.
func (DatabaseType) GormDBDataType(db *gorm.DB, field *schema.Field) string {
	return sqliteEnumDataType(db, field)
}

func (DataSourceStatus) GormDBDataType(db *gorm.DB, field *schema.Field) string {
	return sqliteEnumDataType(db, field)
}

func sqliteEnumDataType(db *gorm.DB, field *schema.Field) string {
	if db == nil || db.Dialector == nil || db.Dialector.Name() != "sqlite" {
		return ""
	}
	enum := field.TagSettings["TYPE"]
	if !strings.HasPrefix(strings.ToLower(enum), "enum(") || !strings.HasSuffix(enum, ")") {
		return ""
	}
	return "TEXT CHECK (`" + field.DBName + "` IN " + enum[len("enum"):] + ")"
}

const (
	// Existing types (Phase 0)
	DatabaseTypeMySQL       DatabaseType = "mysql"
	DatabaseTypeMariaDB     DatabaseType = "mariadb"
	DatabaseTypePostgreSQL  DatabaseType = "postgresql"
	DatabaseTypeOracle      DatabaseType = "oracle"
	DatabaseTypeTrino       DatabaseType = "trino"
	DatabaseTypePresto      DatabaseType = "presto"
	DatabaseTypeOpenLooKeng DatabaseType = "openlookeng"

	// Data Lake Table Formats (Phase 1)
	DatabaseTypeApacheIceberg DatabaseType = "iceberg"
	DatabaseTypeDeltaLake     DatabaseType = "delta_lake"
	DatabaseTypeApacheHudi    DatabaseType = "hudi"

	// Cloud Data Warehouses (Phase 1)
	DatabaseTypeSnowflake  DatabaseType = "snowflake"
	DatabaseTypeDatabricks DatabaseType = "databricks"
	DatabaseTypeRedshift   DatabaseType = "redshift"
	DatabaseTypeBigQuery   DatabaseType = "bigquery"

	// Object Storage (Phase 1)
	DatabaseTypeS3Parquet         DatabaseType = "s3_parquet"
	DatabaseTypeS3ORC             DatabaseType = "s3_orc"
	DatabaseTypeS3Avro            DatabaseType = "s3_avro"
	DatabaseTypeS3CSV             DatabaseType = "s3_csv"
	DatabaseTypeGCSCSV            DatabaseType = "gcs_csv"
	DatabaseTypeS3JSON            DatabaseType = "s3_json"
	DatabaseTypeMinIOParquet      DatabaseType = "minio_parquet"
	DatabaseTypeMinIOCSV          DatabaseType = "minio_csv"
	DatabaseTypeMinIOORC          DatabaseType = "minio_orc"
	DatabaseTypeMinIOAvro         DatabaseType = "minio_avro"
	DatabaseTypeMinIOJSON         DatabaseType = "minio_json"
	DatabaseTypeAlibabaOSSParquet DatabaseType = "oss_parquet"
	DatabaseTypeOSSCSV            DatabaseType = "oss_csv"
	DatabaseTypeAlibabaOSSJSON    DatabaseType = "oss_json"
	DatabaseTypeAlibabaOSSAvro    DatabaseType = "oss_avro"
	DatabaseTypeAlibabaOSSORC     DatabaseType = "oss_orc"
	DatabaseTypeTencentCOSParquet DatabaseType = "cos_parquet"
	DatabaseTypeTencentCOSCSV     DatabaseType = "cos_csv"
	DatabaseTypeTencentCOSJSON    DatabaseType = "cos_json"
	DatabaseTypeTencentCOSORC     DatabaseType = "cos_orc"
	DatabaseTypeTencentCOSAvro    DatabaseType = "cos_avro"
	DatabaseTypeTencentCOSDelta   DatabaseType = "cos_delta"
	DatabaseTypeTencentCOSIceberg DatabaseType = "cos_iceberg"
	DatabaseTypeAzureBlobAvro     DatabaseType = "azure_blob_avro"
	DatabaseTypeAzureBlobORC      DatabaseType = "azure_blob_orc"
	DatabaseTypeAzureBlobCSV      DatabaseType = "azure_blob_csv"
	DatabaseTypeAzureBlobJSON     DatabaseType = "azure_blob_json"
	DatabaseTypeAzureBlobParquet  DatabaseType = "azure_blob_parquet"

	// Missing constants for compilation
	DatabaseTypeOSSDelta              DatabaseType = "oss_delta"
	DatabaseTypeS3Delta               DatabaseType = "s3_delta"
	DatabaseTypeMinIOIceberg          DatabaseType = "minio_iceberg"
	DatabaseTypeAzureDelta            DatabaseType = "azure_delta"
	DatabaseTypeOzoneText             DatabaseType = "ozone_text"
	DatabaseTypeOzoneAvro             DatabaseType = "ozone_avro"
	DatabaseTypeOzoneDelta            DatabaseType = "ozone_delta"
	DatabaseTypeOzoneJSON             DatabaseType = "ozone_json"
	DatabaseTypeOzoneCSV              DatabaseType = "ozone_csv"
	DatabaseTypeAzureParquet          DatabaseType = "azure_parquet"
	DatabaseTypeHDFSJSON              DatabaseType = "hdfs_json"
	DatabaseTypeHDFSText              DatabaseType = "hdfs_text"
	DatabaseTypeHDFSParquetCompressed DatabaseType = "hdfs_parquet_compressed"
	DatabaseTypeMinIODelta            DatabaseType = "minio_delta"

	// Distributed File Systems (Phase 1)
	DatabaseTypeHDFSAvro     DatabaseType = "hdfs_avro"
	DatabaseTypeHDFSORC      DatabaseType = "hdfs_orc"
	DatabaseTypeHDFSParquet  DatabaseType = "hdfs_parquet"
	DatabaseTypeHDFSCSV      DatabaseType = "hdfs_csv"
	DatabaseTypeOzoneParquet DatabaseType = "ozone_parquet"
	DatabaseTypeOzoneORC     DatabaseType = "ozone_orc"

	// OLAP Engines (Phase 1)
	DatabaseTypeClickHouse  DatabaseType = "clickhouse"
	DatabaseTypeApacheDoris DatabaseType = "doris"
	DatabaseTypeStarRocks   DatabaseType = "starrocks"
	DatabaseTypeApacheDruid DatabaseType = "druid"
	DatabaseTypeHologres    DatabaseType = "hologres"

	// Domestic Chinese Databases (Phase 1)
	DatabaseTypeOceanBaseMySQL  DatabaseType = "oceanbase_mysql"
	DatabaseTypeOceanBaseOracle DatabaseType = "oceanbase_oracle"
	DatabaseTypeTiDB            DatabaseType = "tidb"
	DatabaseTypeTDSQL           DatabaseType = "tdsql"
	DatabaseTypeGaussDBMySQL    DatabaseType = "gaussdb_mysql"
	DatabaseTypeGaussDBPostgres DatabaseType = "gaussdb_postgres"
	DatabaseTypeDaMeng          DatabaseType = "dameng"
	DatabaseTypeKingbaseES      DatabaseType = "kingbasees"
	DatabaseTypeGBase8s         DatabaseType = "gbase_8s"
	DatabaseTypeGBase8t         DatabaseType = "gbase_8t"
	DatabaseTypeOscar           DatabaseType = "oscar"
	DatabaseTypeOpenGauss       DatabaseType = "opengauss"

	// Big Data Warehouses
	DatabaseTypeApacheHive DatabaseType = "hive"

	// Traditional databases
	DatabaseTypeSQLServer DatabaseType = "sqlserver"

	// NoSQL databases
	DatabaseTypeMongoDB DatabaseType = "mongodb"

	// Big Data Processing Platforms
	DatabaseTypeMaxCompute DatabaseType = "maxcompute"
)

type DataSourceStatus string

const (
	DataSourceStatusActive   DataSourceStatus = "active"
	DataSourceStatusInactive DataSourceStatus = "inactive"
	DataSourceStatusError    DataSourceStatus = "error"
)

// DataSource represents a database connection configuration. OwnerID and
// TenantID carry the #9 access model: reads are owner/tenant/admin scoped,
// writes are owner/admin only, and rows with both fields empty are legacy
// (visible only to administrators). SharedReadOnly is an explicit,
// operator-managed catalogue publication: authenticated callers can discover
// and query it, while only an administrator can manage it. Name is unique per
// tenant, not globally.
type DataSource struct {
	ID             string           `gorm:"type:char(36);primaryKey" json:"id"`
	Name           string           `gorm:"size:255;not null;uniqueIndex:idx_datasources_tenant_name,priority:2" json:"name"`
	Type           DatabaseType     `gorm:"type:enum('mysql','mariadb','postgresql','oracle','trino','presto','openlookeng','iceberg','delta_lake','hudi','snowflake','databricks','redshift','bigquery','s3_parquet','s3_orc','s3_delta','s3_avro','s3_csv','gcs_csv','s3_json','minio_parquet','minio_csv','minio_orc','minio_avro','minio_json','oss_parquet','oss_csv','oss_json','oss_avro','oss_orc','cos_parquet','cos_csv','cos_json','cos_orc','cos_avro','cos_delta','cos_iceberg','azure_blob_parquet','azure_blob_avro','azure_blob_orc','azure_blob_csv','azure_blob_json','hdfs_avro','hdfs_orc','hdfs_parquet','hdfs_csv','hdfs_json','ozone_parquet','ozone_orc','ozone_csv','clickhouse','doris','starrocks','druid','oceanbase_mysql','oceanbase_oracle','tidb','tdsql','gaussdb_mysql','gaussdb_postgres','dameng','kingbasees','gbase_8s','gbase_8t','oscar','opengauss','oss_delta','minio_iceberg','azure_delta','ozone_text','ozone_avro','ozone_json','azure_parquet','hdfs_text','hdfs_parquet_compressed','minio_delta','hive','sqlserver','hologres','mongodb','maxcompute','ozone_delta');not null" json:"type"`
	Config         DataSourceConfig `gorm:"type:json;not null" json:"config"`
	Status         DataSourceStatus `gorm:"type:enum('active','inactive','error');default:'active'" json:"status"`
	OwnerID        string           `gorm:"size:255;not null;default:'';index" json:"ownerId"`
	TenantID       string           `gorm:"size:255;not null;default:'';index;uniqueIndex:idx_datasources_tenant_name,priority:1" json:"tenantId"`
	SharedReadOnly bool             `gorm:"not null;default:false;index" json:"sharedReadOnly"`
	CreatedAt      time.Time        `json:"created_at"`
	UpdatedAt      time.Time        `json:"updated_at"`
}

// DataSourceConfig holds the connection configuration for a data source
type DataSourceConfig struct {
	Host            string                 `json:"host" validate:"required"`
	Port            int                    `json:"port" validate:"required,min=1,max=65535"`
	Database        string                 `json:"database" validate:"required"`
	Schema          string                 `json:"schema,omitempty"`
	Username        string                 `json:"username" validate:"required"`
	Password        string                 `json:"password"` // Never include this field in API response DTOs
	SSL             bool                   `json:"ssl"`
	SSLMode         string                 `json:"sslMode,omitempty"`
	SSLRootCert     string                 `json:"sslRootCert,omitempty"`
	TLSServerName   string                 `json:"tlsServerName,omitempty"` // Original verified hostname for pinned WorkBuddy sources
	TLSCA           string                 `json:"tlsCA,omitempty"`         // Operator-provisioned trust anchor alias
	Timeout         int                    `json:"timeout"`                 // Connection timeout in seconds, default 30
	MaxPoolSize     int                    `json:"maxPoolSize"`             // Maximum pool size, default 10
	IdleTimeout     int                    `json:"idleTimeout"`             // Idle timeout in seconds, default 600
	MaxLifetime     int                    `json:"maxLifetime"`             // Max connection lifetime in seconds, default 1800
	Timezone        string                 `json:"timezone"`                // Database timezone
	AdditionalProps map[string]interface{} `json:"additionalProps,omitempty"`
}

// Value implements driver.Valuer interface for GORM
func (dsc DataSourceConfig) Value() (driver.Value, error) {
	return json.Marshal(dsc)
}

// Scan implements sql.Scanner interface for GORM
func (dsc *DataSourceConfig) Scan(value interface{}) error {
	if value == nil {
		return nil
	}

	var bytes []byte
	switch v := value.(type) {
	case []byte:
		bytes = v
	case string:
		bytes = []byte(v)
	default:
		// The previous default type-asserted to string and panicked for any
		// other driver value; unsupported types now surface as an error (#122).
		return fmt.Errorf("DataSourceConfig.Scan: unsupported database value type %T, expected JSON as string or []byte", value)
	}

	return json.Unmarshal(bytes, dsc)
}

// TableName returns the table name for the DataSource model
func (DataSource) TableName() string {
	return "data_sources"
}

// BeforeCreate generates a new UUID if ID is empty
func (ds *DataSource) BeforeCreate(tx *gorm.DB) error {
	if ds.ID == "" {
		ds.ID = uuid.New().String()
	}
	return nil
}

// IsSensitiveDataSourceProperty reports whether an additional configuration key may contain a secret.
func IsSensitiveDataSourceProperty(key string) bool {
	normalized := normalizeDataSourcePropertyKey(key)
	for _, marker := range []string{
		"password", "passwd", "token", "secret", "credential", "authorization",
		"privatekey", "private_key", "accesskey", "access_key", "apikey", "api_key",
		"keytab", "credentialsjson", "credentials_json", "ssl_key", "ssl_cert", "ssl_ca",
		"signature", "sharedkey", "shared_key", "clientkey", "client_key",
		"signingkey", "signing_key", "encryptionkey", "encryption_key", "jwt", "bearer",
	} {
		if strings.Contains(normalized, marker) {
			return true
		}
	}
	return normalized == "sig" || strings.HasSuffix(normalized, "_sig")
}

func normalizeDataSourcePropertyKey(key string) string {
	characters := []rune(strings.NewReplacer("-", "_", ".", "_").Replace(key))
	var normalized strings.Builder
	normalized.Grow(len(key))
	for i, character := range characters {
		if i > 0 && unicode.IsUpper(character) {
			previous := characters[i-1]
			nextIsLower := i+1 < len(characters) && unicode.IsLower(characters[i+1])
			if unicode.IsLower(previous) || unicode.IsDigit(previous) || (unicode.IsUpper(previous) && nextIsLower) {
				normalized.WriteByte('_')
			}
		}
		normalized.WriteRune(unicode.ToLower(character))
	}
	return normalized.String()
}

// IsValidDatabaseType checks if a database type is valid
func IsValidDatabaseType(dbType string) bool {
	switch DatabaseType(dbType) {
	case DatabaseTypeMySQL, DatabaseTypeMariaDB, DatabaseTypePostgreSQL, DatabaseTypeOracle, DatabaseTypeTrino, DatabaseTypePresto, DatabaseTypeOpenLooKeng,
		DatabaseTypeApacheIceberg, DatabaseTypeDeltaLake, DatabaseTypeApacheHudi,
		DatabaseTypeSnowflake, DatabaseTypeDatabricks, DatabaseTypeRedshift, DatabaseTypeBigQuery,
		DatabaseTypeS3Parquet, DatabaseTypeS3ORC, DatabaseTypeS3Delta, DatabaseTypeS3Avro, DatabaseTypeS3CSV, DatabaseTypeGCSCSV, DatabaseTypeS3JSON,
		DatabaseTypeMinIOParquet, DatabaseTypeMinIOCSV, DatabaseTypeMinIOORC, DatabaseTypeMinIOAvro, DatabaseTypeMinIOJSON, DatabaseTypeAlibabaOSSParquet, DatabaseTypeOSSCSV, DatabaseTypeAlibabaOSSJSON, DatabaseTypeAlibabaOSSAvro, DatabaseTypeAlibabaOSSORC, DatabaseTypeTencentCOSParquet, DatabaseTypeTencentCOSCSV, DatabaseTypeTencentCOSJSON, DatabaseTypeTencentCOSORC, DatabaseTypeTencentCOSAvro, DatabaseTypeTencentCOSDelta, DatabaseTypeTencentCOSIceberg, DatabaseTypeAzureBlobAvro, DatabaseTypeAzureBlobORC, DatabaseTypeAzureBlobCSV, DatabaseTypeAzureBlobJSON, DatabaseTypeAzureBlobParquet,
		DatabaseTypeHDFSAvro, DatabaseTypeHDFSORC, DatabaseTypeHDFSParquet, DatabaseTypeHDFSCSV, DatabaseTypeOzoneParquet, DatabaseTypeOzoneORC,
		DatabaseTypeClickHouse, DatabaseTypeApacheDoris, DatabaseTypeStarRocks, DatabaseTypeApacheDruid,
		DatabaseTypeOceanBaseMySQL, DatabaseTypeOceanBaseOracle, DatabaseTypeTiDB, DatabaseTypeTDSQL,
		DatabaseTypeGaussDBMySQL, DatabaseTypeGaussDBPostgres, DatabaseTypeDaMeng, DatabaseTypeKingbaseES,
		DatabaseTypeGBase8s, DatabaseTypeGBase8t, DatabaseTypeOscar, DatabaseTypeOpenGauss,
		DatabaseTypeOSSDelta, DatabaseTypeMinIOIceberg, DatabaseTypeAzureDelta, DatabaseTypeOzoneText, DatabaseTypeOzoneDelta,
		DatabaseTypeOzoneAvro, DatabaseTypeOzoneJSON, DatabaseTypeOzoneCSV, DatabaseTypeAzureParquet, DatabaseTypeHDFSJSON, DatabaseTypeHDFSText, DatabaseTypeHDFSParquetCompressed,
		DatabaseTypeMinIODelta, DatabaseTypeApacheHive, DatabaseTypeSQLServer, DatabaseTypeHologres, DatabaseTypeMongoDB, DatabaseTypeMaxCompute:
		return true
	default:
		return false
	}
}

// GetDatabaseCategory returns the category of a database type
func GetDatabaseCategory(dbType DatabaseType) string {
	switch dbType {
	case DatabaseTypeTrino, DatabaseTypePresto, DatabaseTypeOpenLooKeng:
		return "query_engine"
	case DatabaseTypeApacheIceberg, DatabaseTypeDeltaLake, DatabaseTypeApacheHudi:
		return "table_formats"
	case DatabaseTypeSnowflake, DatabaseTypeDatabricks, DatabaseTypeRedshift, DatabaseTypeBigQuery, DatabaseTypeApacheHive, DatabaseTypeMaxCompute:
		return "warehouses"
	case DatabaseTypeS3Parquet, DatabaseTypeS3ORC, DatabaseTypeS3Delta, DatabaseTypeS3Avro, DatabaseTypeS3CSV, DatabaseTypeGCSCSV, DatabaseTypeS3JSON,
		DatabaseTypeMinIOParquet, DatabaseTypeMinIOCSV, DatabaseTypeMinIOORC, DatabaseTypeMinIOAvro, DatabaseTypeMinIOJSON, DatabaseTypeAlibabaOSSParquet, DatabaseTypeOSSCSV, DatabaseTypeAlibabaOSSJSON, DatabaseTypeAlibabaOSSAvro, DatabaseTypeAlibabaOSSORC, DatabaseTypeTencentCOSParquet, DatabaseTypeTencentCOSCSV, DatabaseTypeTencentCOSJSON, DatabaseTypeTencentCOSORC, DatabaseTypeTencentCOSAvro, DatabaseTypeTencentCOSDelta, DatabaseTypeTencentCOSIceberg, DatabaseTypeAzureBlobAvro, DatabaseTypeAzureBlobORC, DatabaseTypeAzureBlobCSV, DatabaseTypeAzureBlobJSON, DatabaseTypeAzureBlobParquet,
		DatabaseTypeOSSDelta, DatabaseTypeMinIOIceberg, DatabaseTypeAzureDelta, DatabaseTypeAzureParquet, DatabaseTypeMinIODelta, DatabaseTypeOzoneParquet, DatabaseTypeOzoneORC, DatabaseTypeOzoneText, DatabaseTypeOzoneAvro, DatabaseTypeOzoneJSON, DatabaseTypeOzoneCSV, DatabaseTypeOzoneDelta:
		return "object_storage"
	case DatabaseTypeHDFSAvro, DatabaseTypeHDFSORC, DatabaseTypeHDFSParquet, DatabaseTypeHDFSCSV,
		DatabaseTypeHDFSJSON, DatabaseTypeHDFSText, DatabaseTypeHDFSParquetCompressed:
		return "filesystems"
	case DatabaseTypeClickHouse, DatabaseTypeApacheDoris, DatabaseTypeStarRocks, DatabaseTypeApacheDruid, DatabaseTypeHologres:
		return "olap"
	case DatabaseTypeMongoDB:
		return "nosql"
	case DatabaseTypeOceanBaseMySQL, DatabaseTypeOceanBaseOracle, DatabaseTypeTiDB, DatabaseTypeTDSQL,
		DatabaseTypeGaussDBMySQL, DatabaseTypeGaussDBPostgres, DatabaseTypeDaMeng, DatabaseTypeKingbaseES,
		DatabaseTypeGBase8s, DatabaseTypeGBase8t, DatabaseTypeOscar, DatabaseTypeOpenGauss:
		return "domestic"
	default:
		return "traditional"
	}
}

// RequiresSQLProtocol reports whether a domestic database type belongs to the
// legacy MySQL/PostgreSQL compatibility set. Native databases and other driver
// families are outside this helper's scope; use driver capabilities for SQL support.
func RequiresSQLProtocol(dbType DatabaseType) bool {
	switch dbType {
	case DatabaseTypeOceanBaseMySQL, DatabaseTypeTiDB, DatabaseTypeTDSQL,
		DatabaseTypeGaussDBMySQL, DatabaseTypeGBase8t:
		return true // MySQL protocol
	case DatabaseTypeGaussDBPostgres, DatabaseTypeKingbaseES,
		DatabaseTypeOscar, DatabaseTypeOpenGauss:
		return true // PostgreSQL protocol
	default:
		return false
	}
}
