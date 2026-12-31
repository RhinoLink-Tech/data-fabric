package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/auditlog"
	"github.com/RhinoLink-Tech/data-fabric/internal/config"
	"github.com/RhinoLink-Tech/data-fabric/internal/controller"
	"github.com/RhinoLink-Tech/data-fabric/internal/database"
	"github.com/RhinoLink-Tech/data-fabric/internal/database/metadata"
	"github.com/RhinoLink-Tech/data-fabric/internal/mcp"
	"github.com/RhinoLink-Tech/data-fabric/internal/middleware"
	"github.com/RhinoLink-Tech/data-fabric/internal/replicarouting"
	"github.com/RhinoLink-Tech/data-fabric/internal/repository"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/RhinoLink-Tech/data-fabric/internal/service"
	"github.com/RhinoLink-Tech/data-fabric/internal/unified_service"
	"github.com/RhinoLink-Tech/data-fabric/internal/utils/sql_translator"
	"github.com/RhinoLink-Tech/data-fabric/internal/workbuddy/tunnelbridge"

	"github.com/gin-gonic/gin"
	_ "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// auditQueueSize bounds the REST audit write queue in memory; when the metadata
// database lags behind request throughput, request completion pauses instead of
// accumulating events without limit.
const auditQueueSize = 1024

func main() {
	// Offline administrative snapshots do not require a running server or its
	// identity secrets. They are available only in the experimental build.
	if len(os.Args) > 1 && os.Args[1] == "sqlite-metadata" {
		if err := runSQLiteSnapshot(os.Args[2:]); err != nil {
			log.Fatal("SQLite metadata snapshot: ", err)
		}
		fmt.Println("SQLite metadata snapshot created")
		return
	}
	// Load configuration
	cfg, err := config.Load()
	if err != nil {
		log.Fatal("Failed to load configuration:", err)
	}
	if err := cfg.ValidateStartup(); err != nil {
		log.Fatal("Invalid startup configuration: ", err)
	}
	if len(os.Args) > 1 && os.Args[1] == "workbuddy-check-shared-catalog" {
		if len(os.Args) != 2 {
			log.Fatal("WorkBuddy shared catalog preflight takes no arguments")
		}
		count, err := checkWorkbuddySharedCatalog(cfg)
		if err != nil {
			log.Fatal("WorkBuddy shared catalog preflight: ", err)
		}
		fmt.Printf("Shared sample catalog passed policy validation (%d entries); connectivity and TLS certificates were not checked.\n", count)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "workbuddy-seed-synthetic" {
		if err := runWorkbuddySeed(cfg, os.Args[2:]); err != nil {
			log.Fatal("WorkBuddy synthetic source: ", err)
		}
		fmt.Println("Synthetic source ready")
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "workbuddy-grant" {
		if err := runWorkbuddyGrant(cfg, os.Args[2:]); err != nil {
			log.Fatal("WorkBuddy grant: ", err)
		}
		printWorkbuddyGrantResult()
		return
	}

	vault, err := security.LoadCredentialVaultFromEnv()
	if err != nil {
		log.Fatal("Failed to load credential encryption keys: ", err)
	}
	if len(os.Args) > 1 && os.Args[1] == "workbuddy-plan-shared-migration" {
		if err := runSharedMigrationPlan(cfg, vault, os.Args[2:]); err != nil {
			log.Fatal("Shared sample migration plan: ", err)
		}
		return
	}

	auditLink := filepath.Base(os.Args[0]) == "credential-audit"
	if auditLink || (len(os.Args) > 1 && os.Args[1] == "audit-source-credentials") {
		auditArgs := os.Args[1:]
		if !auditLink {
			auditArgs = os.Args[2:]
		}
		count, err := auditSourceCredentials(cfg, vault, auditArgs)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Verified credentials for %d stored data sources\n", count)
		return
	}

	// Check if MCP server mode is enabled
	if cfg.MCP.Enabled {
		if err := cfg.MCP.Validate(); err != nil {
			log.Fatal("Invalid MCP configuration: ", err)
		}
		log.Printf("Starting Data Fabric MCP server with %s transport...", cfg.MCP.Transport)
		if err := startMCPServer(cfg, vault); err != nil {
			log.Fatal("Failed to start MCP server:", err)
		}
		return
	}

	// Normal HTTP server mode
	if err := startHTTPServer(cfg, vault); err != nil {
		log.Fatal("Failed to start HTTP server: ", err)
	}
}

func newTablePolicyManager(db *gorm.DB, cfg *config.Config, authorizer *security.TableAuthorizer) (*security.TablePolicyManager, error) {
	if cfg == nil {
		return nil, nil
	}
	manager, err := security.NewTablePolicyManager(db, authorizer, cfg.TableAuthorization, cfg.Routing.PolicyRevision)
	if err != nil {
		return nil, fmt.Errorf("initialize table policy manager: %w", err)
	}
	if cfg.Security.EnableAccessApprovals {
		if manager == nil || !cfg.Security.EnableAuth || !cfg.Security.EnforceReadOnly || !cfg.TableAuthorization.Enabled {
			return nil, fmt.Errorf("access approvals require authentication, read-only sources and managed table policies")
		}
		if err := manager.EnableAccessApprovals(); err != nil {
			return nil, err
		}
	}
	return manager, nil
}

func wirePolicyColumns(manager *security.TablePolicyManager, extractor *metadata.MetadataExtractor) {
	manager.SetColumnProbe(func(ctx context.Context, id, schema, table string) (map[string]string, error) {
		info, err := extractor.ExtractTableSchemaInSchema(ctx, id, schema, table)
		if err != nil || info == nil || info.Name != table || info.Schema != schema || len(info.Columns) == 0 {
			return nil, security.ErrScopeMismatch
		}
		cols := make(map[string]string, len(info.Columns))
		for _, c := range info.Columns {
			if _, dup := cols[c.Name]; dup || c.Name == "" || c.Type == "" {
				return nil, security.ErrScopeMismatch
			}
			cols[c.Name] = c.Type
		}
		return cols, nil
	})
}

func configureManagedTablePolicyMetrics(manager *security.TablePolicyManager) {
	middleware.SetManagedTablePolicyStatusProvider(nil)
	if manager == nil {
		return
	}
	manager.SetSyncFailureObserver(middleware.RecordManagedTablePolicySyncFailure)
	middleware.SetManagedTablePolicyStatusProvider(func() middleware.ManagedTablePolicyStatus {
		status := manager.Status()
		return middleware.ManagedTablePolicyStatus{
			Configured: status.Revision != "",
			Fresh:      status.Fresh,
			LastSync:   status.LastSyncAt,
		}
	})
}

func newRouteOwner(cfg config.RoutingConfig, pool string) (*replicarouting.Owner, error) {
	if !cfg.Enabled {
		return nil, nil
	}
	keys, err := replicarouting.ParseKeyRing(cfg.DeploymentID, os.Getenv("DATA_FABRIC_ROUTING_KEYS"))
	if err != nil {
		return nil, err
	}
	return keys.NewOwner(os.Getenv("DATA_FABRIC_ROUTING_ACTIVE_KEY_ID"), pool, cfg.OwnerSlot)
}

func startHTTPServer(cfg *config.Config, vault *security.CredentialVault) error {
	// Validate settings before connecting to the metadata database.
	if err := cfg.ValidateStartup(); err != nil {
		return fmt.Errorf("invalid startup configuration: %w", err)
	}

	routing, err := newRouteOwner(cfg.Routing, replicarouting.REST)
	if err != nil {
		return err
	}
	translationManager, err := newSQLTranslationManager(cfg)
	if err != nil {
		return err
	}

	// Set Gin mode
	if cfg.Server.Mode == "release" {
		gin.SetMode(gin.ReleaseMode)
	}

	// Initialize database connection
	db, err := config.InitDatabase(cfg)
	if err != nil {
		return fmt.Errorf("failed to initialize database: %w", err)
	}

	// Auto migrate database schema
	if err := repository.MigrateDataSourceSchema(db); err != nil {
		return fmt.Errorf("database schema migration failed: %w", err)
	}
	auditStore, err := initializeAuditStore(db, cfg)
	if err != nil {
		return err
	}

	// Migrate old plaintext records and rotate any ciphertext before serving requests.
	datasourceRepo, err := repository.NewDataSourceRepository(db, vault)
	if err != nil {
		return fmt.Errorf("failed to initialize data-source repository: %w", err)
	}
	migrated, err := datasourceRepo.MigrateCredentials(context.Background())
	if err != nil {
		return fmt.Errorf("credential migration failed; refusing to start: %w", err)
	}
	if migrated > 0 {
		log.Printf("Encrypted or rotated credentials for %d data sources", migrated)
	}

	// Initialize infrastructure
	tokenManager := security.NewTokenManager(vault)
	connPool := database.NewConnectionPool(database.GetDriverRegistry(), tokenManager, vault, cfg.Security.EnforceReadOnly)
	tokenStore, ok := datasourceRepo.(security.TokenStore)
	if !ok {
		return fmt.Errorf("data-source repository does not support encrypted access-token storage")
	}
	connPool.SetTokenStore(tokenStore)
	connPool.StartTokenRotation(context.Background())
	// Query sessions and cursors are closed before connection pools and the
	// metadata database unwind (#32).
	defer closeGatewayResources(db, connPool)
	stopGapWriter := startAuditGapWriter(auditStore, 5*time.Second)
	defer stopGapWriter()
	healthChecker := database.NewHealthChecker(connPool)

	// Initialize security
	jwtManager := security.NewJWTManager(cfg.Security.JWTSecret, cfg.Security.JWTExpiration, cfg.Security.LocalJWTRequireRealm)
	authMiddleware := security.NewAuthMiddleware(jwtManager)

	// Initialize rate limiting
	rateLimitConfig := middleware.RateLimiterConfig{
		RPM:             cfg.Security.RateLimitPerMinute,
		Burst:           cfg.Security.RateLimitBurst,
		CleanupInterval: 5 * time.Minute,
	}
	rateLimiter := middleware.NewRateLimiter(rateLimitConfig)

	// Initialize services
	datasourceService := service.NewDataSourceService(datasourceRepo, connPool, healthChecker)
	tableAuthorizer := security.NewTableAuthorizerWithRowSources(cfg.TableAuthorization, datasourceRepo.GetForRevalidation)
	tablePolicyManager, err := newTablePolicyManager(db, cfg, tableAuthorizer)
	if err != nil {
		return err
	}
	configureManagedTablePolicyMetrics(tablePolicyManager)
	if tablePolicyManager != nil {
		wirePolicyColumns(tablePolicyManager, metadata.NewMetadataExtractor(connPool, datasourceRepo))
		tablePolicyManager.Start(context.Background())
		defer tablePolicyManager.Stop()
	}

	// Initialize streaming and pagination services with one shared table policy.
	queryStats := service.NewQueryStatsTracker()
	queryAdmissionLimiter := service.NewQueryAdmissionLimiterWithRateLimit(
		cfg.Query.MaxConcurrentQueries,
		cfg.Query.MaxConcurrentQueriesPerTenant,
		cfg.Query.RateLimitPerMinutePerTenant,
		cfg.Query.RateLimitBurstPerTenant,
	)
	middleware.SetQueryAdmissionCapacityProvider(queryAdmissionLimiter.CapacitySnapshot)
	queryBudgets := service.QueryBudgetLimits{
		MaxRows:     cfg.Query.MaxResultRows,
		MaxBytes:    cfg.Query.MaxResultBytes,
		MaxDuration: time.Duration(cfg.Query.MaxDurationSeconds) * time.Second,
	}
	paginationService, streamingService := service.NewGatewayQueryServicesWithBudgets(datasourceRepo, connPool, cfg.Query.PreferStreaming,
		tableAuthorizer, queryStats, queryAdmissionLimiter, time.Duration(cfg.Query.SessionTTLSeconds)*time.Second, queryBudgets, translationManager)
	bindDataSourceStreamInvalidation(connPool, streamingService)
	var stopStreaming func()
	var queryOwner *unifiedservice.OwnerLifecycle
	var queryCleanup sync.Once
	shutdownQueryServices := func() {
		queryCleanup.Do(func() {
			if stopStreaming != nil {
				stopStreaming()
			} else if err := streamingService.Shutdown(); err != nil {
				log.Printf("failed to close streaming resources during shutdown: %v", err)
			}
			paginationService.Shutdown()
		})
	}
	defer shutdownQueryServices()
	if cfg.Routing.Enabled {
		queryOwner = unifiedservice.NewOwnerLifecycle(cfg.Routing.DrainTimeout(), func(now time.Time) int {
			return paginationService.LiveSessionCount(now) + streamingService.LiveSessionCount(now)
		}, shutdownQueryServices)
		queryOwner.SetIdentity(routing.Slot(), routing.BootID())
	}
	unifiedQueryService := unifiedservice.NewUnifiedQueryServiceWithOwner(paginationService, streamingService, cfg, queryOwner, routing)

	// Initialize controllers
	datasourceController := controller.NewDataSourceController(datasourceService)
	datasourceController.SetConnectionTester(healthChecker)
	queryController := controller.NewQueryController(unifiedQueryService)
	databaseController := controller.NewDatabaseController(datasourceRepo, healthChecker)
	healthController := controller.NewHealthController(db)
	sqlTranslationController := controller.NewSQLTranslationController(translationManager)
	var auditController *controller.AuditController
	if auditStore != nil {
		auditController = controller.NewAuditController(auditStore)
	}
	var tablePolicyController *controller.TablePolicyController
	if tablePolicyManager != nil {
		tablePolicyController = controller.NewTablePolicyController(tablePolicyManager)
	}

	// Keep synchronous REST auditing by default. The explicitly opted-in
	// in-memory queue trades crash durability for reduced request latency.
	// Its deferred drain runs before the metadata database closes. MCP remains
	// synchronous.
	var auditRecorder auditlog.Recorder
	flushAuditRecorder := func() {}
	if auditStore != nil {
		auditRecorder = auditStore
		if cfg.Audit.AsyncEnabled {
			recorder := auditlog.NewAsyncRecorder(auditStore, auditQueueSize)
			auditRecorder = recorder
			flushAuditRecorder = recorder.Close
		}
	}
	defer flushAuditRecorder()

	// Create Gin router
	router := newRouter(routerDeps{
		cfg:                      cfg,
		authMiddleware:           authMiddleware,
		rateLimiter:              rateLimiter,
		healthController:         healthController,
		datasourceController:     datasourceController,
		queryController:          queryController,
		databaseController:       databaseController,
		sqlTranslationController: sqlTranslationController,
		auditController:          auditController,
		auditRecorder:            auditRecorder,
		tableAuthorizer:          tableAuthorizer,
		tablePolicyController:    tablePolicyController,
		queryOwner:               queryOwner,
	})

	// Bind the listener before anything else starts so an invalid or occupied
	// bind address fails startup with the actual address in the error (#127).
	listenAddr := cfg.HTTPListenAddress()
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("failed to bind HTTP listener %s: %w", listenAddr, err)
	}

	log.Printf("Starting server on %s", listenAddr)
	log.Printf("Health check available at: http://localhost:%s/health", cfg.Server.Port)
	log.Printf("API documentation: http://localhost:%s/swagger/index.html", cfg.Server.Port)

	server := newHTTPServer(listener.Addr().String(), router, cfg.Server)
	serverCtx, stopServer := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopServer()

	stopStreaming = startStreamingMaintenance(serverCtx, streamingService)
	if queryOwner != nil {
		defer queryOwner.Shutdown()
	}
	stopAuditCleanup := startAuditRetentionMaintenance(serverCtx, auditStore)
	defer stopAuditCleanup()

	listenResult := make(chan error, 1)
	go func() {
		listenResult <- server.Serve(listener)
	}()

	select {
	case err := <-listenResult:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("failed to start server: %w", err)
		}
		return nil
	case <-serverCtx.Done():
		if queryOwner != nil {
			queryOwner.Shutdown()
		}
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		shutdownErr := server.Shutdown(shutdownCtx)
		cancel()
		listenErr := <-listenResult
		if shutdownErr != nil {
			_ = server.Close()
			return fmt.Errorf("failed to shut down HTTP server: %w", shutdownErr)
		}
		if listenErr != nil && !errors.Is(listenErr, http.ErrServerClosed) {
			return fmt.Errorf("failed to stop HTTP server: %w", listenErr)
		}
		return nil
	}
}

// metadataDB is the handle shutdown needs from the metadata database; the
// narrow interface keeps the helper testable without a live gorm instance.
type metadataDB interface{ DB() (*sql.DB, error) }

// auditFingerprintSecret selects the key used to HMAC audit query fingerprints
// (S3). A dedicated audit.fingerprint_secret wins over the JWT secret so the
// two keys rotate independently; an unset or blank value falls back to the
// historical reuse of the JWT secret, keeping digest values stable for existing
// deployments on upgrade.
func auditFingerprintSecret(cfg *config.Config) string {
	if cfg == nil {
		return ""
	}
	if key := cfg.Audit.FingerprintSecret; strings.TrimSpace(key) != "" {
		return key
	}
	return cfg.Security.JWTSecret
}

func initializeAuditStore(db *gorm.DB, cfg *config.Config) (*auditlog.Store, error) {
	if cfg == nil || !cfg.Audit.Enabled {
		return nil, nil
	}
	if err := auditlog.Migrate(db); err != nil {
		return nil, fmt.Errorf("audit schema migration failed: %w", err)
	}
	store, err := auditlog.NewStore(db, auditFingerprintSecret(cfg), cfg.Audit.RetentionDays)
	if err != nil {
		return nil, err
	}
	if _, err := store.PruneExpired(context.Background()); err != nil {
		return nil, fmt.Errorf("audit retention cleanup failed: %w", err)
	}
	return store, nil
}

// Register before the async recorder so the final flush runs after its drain
// and while the metadata database is still available.
func startAuditGapWriter(store *auditlog.Store, interval time.Duration) func() {
	if store == nil {
		return func() {}
	}
	flush := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		return store.FlushGaps(ctx)
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		failing := false
		for {
			select {
			case <-stop:
				if err := flush(); err != nil {
					log.Print("audit gap summaries could not be saved before shutdown")
				}
				return
			case <-ticker.C:
				err := flush()
				if err != nil && !failing {
					log.Print("audit gap summaries pending, will retry")
				}
				failing = err != nil
			}
		}
	}()
	return func() { close(stop); <-done }
}

func startAuditRetentionMaintenance(parent context.Context, store *auditlog.Store) func() {
	if store == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cleanupCtx, cleanupCancel := context.WithTimeout(ctx, 10*time.Second)
				if _, err := store.PruneExpired(cleanupCtx); err != nil {
					log.Printf("failed to prune expired audit events: %v", err)
				}
				cleanupCancel()
			}
		}
	}()
	return func() { cancel(); <-done }
}

func bindDataSourceStreamInvalidation(pool *database.ConnectionPool, streams service.StreamingService) {
	closer, ok := streams.(interface {
		CloseDataSourceStreams(string) int
	})
	if !ok {
		return
	}
	pool.SetDataSourceInvalidationHandler(func(dataSourceID string) {
		if closed := closer.CloseDataSourceStreams(dataSourceID); closed > 0 {
			log.Printf("closed %d active stream(s) after data source %s changed", closed, dataSourceID)
		}
	})
}

// closeGatewayResources releases the pooled data-source connections and the
// metadata database during process shutdown, after in-flight requests have
// drained. It is best-effort: failures are logged, never fatal, so one
// stubborn connection cannot block the rest of the cleanup (#32).
func closeGatewayResources(db metadataDB, pool *database.ConnectionPool) {
	if pool != nil {
		if err := pool.CloseAll(); err != nil {
			log.Printf("failed to close data-source connection pools during shutdown: %v", err)
		}
	}
	if db != nil {
		sqlDB, err := db.DB()
		if err != nil {
			log.Printf("failed to resolve metadata database handle during shutdown: %v", err)
			return
		}
		if err := sqlDB.Close(); err != nil {
			log.Printf("failed to close metadata database during shutdown: %v", err)
		}
	}
}

func startStreamingMaintenance(parent context.Context, streamingService service.StreamingService) func() {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	go func() {
		defer close(done)
		streamingService.StartCleanupRoutine(ctx, time.Minute)
	}()

	return func() {
		cancel()
		<-done
		if err := streamingService.Shutdown(); err != nil {
			log.Printf("failed to close streaming resources during shutdown: %v", err)
		}
	}
}

func startMCPServer(cfg *config.Config, vault *security.CredentialVault) error {
	if err := cfg.ValidateStartup(); err != nil {
		return fmt.Errorf("invalid startup configuration: %w", err)
	}
	workbuddy, err := readWorkbuddyConfig(cfg)
	if err != nil {
		return err
	}
	routing, err := newRouteOwner(cfg.Routing, replicarouting.MCP)
	if err != nil {
		return err
	}

	translationManager, err := newSQLTranslationManager(cfg)
	if err != nil {
		return err
	}

	var tokenValidator mcp.MCPTokenValidator
	if strings.TrimSpace(cfg.MCP.Transport) == config.MCPTransportStreamableHTTP {
		tokenValidator, err = newMCPTokenValidator(context.Background(), cfg)
		if err != nil {
			return fmt.Errorf("failed to initialize remote MCP token validation: %w", err)
		}
	}

	enterprise, err := readEnterpriseEndpoint(cfg, workbuddy != nil)
	if err != nil {
		return err
	}
	tokenValidator, enterpriseRoute, err := enterprise.configure(cfg.MCP.OIDCIssuer, tokenValidator)
	if err != nil {
		return err
	}

	db, err := config.InitDatabase(cfg)
	if err != nil {
		return fmt.Errorf("failed to initialize database: %w", err)
	}

	if err := repository.MigrateDataSourceSchema(db); err != nil {
		return fmt.Errorf("database schema migration failed: %w", err)
	}
	auditStore, err := initializeAuditStore(db, cfg)
	if err != nil {
		return err
	}
	datasourceRepo, err := repository.NewDataSourceRepository(db, vault)
	if err != nil {
		return fmt.Errorf("failed to initialize data-source repository: %w", err)
	}
	migrated, err := datasourceRepo.MigrateCredentials(context.Background())
	if err != nil {
		return fmt.Errorf("credential migration failed; refusing to start: %w", err)
	}
	if migrated > 0 {
		log.Printf("Encrypted or rotated credentials for %d data sources", migrated)
	}

	tokenManager := security.NewTokenManager(vault)
	var connPool *database.ConnectionPool
	if workbuddy == nil {
		connPool = database.NewConnectionPool(database.GetDriverRegistry(), tokenManager, vault, cfg.Security.EnforceReadOnly)
	} else {
		connPool, err = database.NewRestrictedConnectionPool(database.GetDriverRegistry(), tokenManager, vault, cfg.Security.EnforceReadOnly, workbuddy.policy)
		if err != nil {
			return fmt.Errorf("failed to initialize WorkBuddy restricted pool: %w", err)
		}
	}
	tokenStore, ok := datasourceRepo.(security.TokenStore)
	if !ok {
		return fmt.Errorf("data-source repository does not support encrypted access-token storage")
	}
	connPool.SetTokenStore(tokenStore)
	connPool.StartTokenRotation(context.Background())
	// The query lifecycle cleanup below runs before connection pools and the
	// metadata database are closed (#32).
	defer closeGatewayResources(db, connPool)
	stopGapWriter := startAuditGapWriter(auditStore, 5*time.Second)
	defer stopGapWriter()
	tableAuthorizer := security.NewTableAuthorizerWithRowSources(cfg.TableAuthorization, datasourceRepo.GetForRevalidation)
	tablePolicyManager, err := newTablePolicyManager(db, cfg, tableAuthorizer)
	if err != nil {
		return err
	}
	configureManagedTablePolicyMetrics(tablePolicyManager)
	if tablePolicyManager != nil {
		wirePolicyColumns(tablePolicyManager, metadata.NewMetadataExtractor(connPool, datasourceRepo))
		tablePolicyManager.Start(context.Background())
		defer tablePolicyManager.Stop()
	}
	queryStats := service.NewQueryStatsTracker()
	queryAdmissionLimiter := service.NewQueryAdmissionLimiterWithRateLimit(
		cfg.Query.MaxConcurrentQueries,
		cfg.Query.MaxConcurrentQueriesPerTenant,
		cfg.Query.RateLimitPerMinutePerTenant,
		cfg.Query.RateLimitBurstPerTenant,
	)
	middleware.SetQueryAdmissionCapacityProvider(queryAdmissionLimiter.CapacitySnapshot)
	queryBudgets := service.QueryBudgetLimits{
		MaxRows:     cfg.Query.MaxResultRows,
		MaxBytes:    cfg.Query.MaxResultBytes,
		MaxDuration: time.Duration(cfg.Query.MaxDurationSeconds) * time.Second,
	}
	paginationService, streamingService := service.NewGatewayQueryServicesWithBudgets(datasourceRepo, connPool, cfg.Query.PreferStreaming,
		tableAuthorizer, queryStats, queryAdmissionLimiter, time.Duration(cfg.Query.SessionTTLSeconds)*time.Second, queryBudgets, translationManager)
	bindDataSourceStreamInvalidation(connPool, streamingService)
	var routedTransport *mcp.OwnerTransport
	var stopStreaming func()
	var queryOwner *unifiedservice.OwnerLifecycle
	var queryCleanup sync.Once
	shutdownQueryServices := func() {
		queryCleanup.Do(func() {
			if routedTransport != nil {
				routedTransport.Close()
			}
			if stopStreaming != nil {
				stopStreaming()
			} else if err := streamingService.Shutdown(); err != nil {
				log.Printf("failed to close streaming resources during shutdown: %v", err)
			}
			paginationService.Shutdown()
		})
	}
	if routing != nil {
		queryOwner = unifiedservice.NewOwnerLifecycle(cfg.Routing.DrainTimeout(), func(now time.Time) int {
			pending := paginationService.LiveSessionCount(now) + streamingService.LiveSessionCount(now)
			if routedTransport != nil {
				pending += routedTransport.LiveSessionCount()
			}
			return pending
		}, shutdownQueryServices)
		queryOwner.SetIdentity(routing.Slot(), routing.BootID())
	}
	defer func() {
		if queryOwner != nil {
			queryOwner.Shutdown()
		} else {
			shutdownQueryServices()
		}
	}()
	queryService := unifiedservice.NewUnifiedQueryServiceWithOwner(paginationService, streamingService, cfg, queryOwner, routing)
	metadataExtractor := metadata.NewMetadataExtractor(connPool, datasourceRepo)
	mcpServer := mcp.NewMCPServerWithTableAuthorizer(queryService, datasourceRepo, metadataExtractor, tableAuthorizer, translationManager)
	mcpServer.SetAuditRecorder(auditStore)
	mcpServer.SetTablePolicyManager(tablePolicyManager)
	if err := configureMemberGrants(cfg, mcpServer); err != nil {
		return err
	}
	if strings.TrimSpace(cfg.MCP.Transport) == config.MCPTransportStreamableHTTP {
		mcpServer.SetDataSourceManagementService(service.NewDataSourceService(datasourceRepo, connPool, database.NewHealthChecker(connPool)))
		mcpServer.SetSourceConnectivityTester(database.NewHealthChecker(connPool))
	}

	var onboardingOverlay func(http.Handler) http.Handler
	if workbuddy != nil {
		rt, e := workbuddy.start(context.Background(), cfg, db, vault, connPool, mcpServer)
		if e != nil {
			return e
		}
		defer rt.Close()
		onboardingOverlay = func(next http.Handler) http.Handler {
			return workbuddyHTTPOverlay(next, rt.Handler, rt.Guard)
		}
	}
	selfServiceMode := strings.TrimSpace(os.Getenv("DATA_FABRIC_WORKBUDDY_SELF_SERVICE"))
	if selfServiceMode != "" && selfServiceMode != "false" && selfServiceMode != "true" {
		return errors.New("invalid WorkBuddy self-service toggle")
	}
	if selfServiceMode == "true" {
		trusted, ok := tokenValidator.(*security.OIDCTokenValidator)
		if workbuddy == nil || !ok || trusted == nil || !strings.EqualFold(cfg.MCP.AuthMode, config.MCPAuthModeOIDC) {
			return errors.New("self-service requires isolated WorkBuddy OIDC onboarding")
		}
		issuer, auditKey := cfg.MCP.OIDCIssuer, cfg.Security.JWTSecret
		templateID := strings.TrimSpace(os.Getenv("DATA_FABRIC_WORKBUDDY_SELF_SERVICE_TEMPLATE_ID"))
		if _, err := uuid.Parse(templateID); err != nil {
			return errors.New("self-service requires an approved synthetic source template")
		}
		sharedPath := strings.TrimSpace(os.Getenv("DATA_FABRIC_WORKBUDDY_SHARED_TEST_CATALOG"))
		sharedEnabled := sharedPath != "" || db.Migrator().HasTable(&sharedTestSourceRecord{})
		if sharedEnabled {
			if err := db.AutoMigrate(&sharedTestSourceRecord{}); err != nil {
				return errors.New("shared source registry unavailable")
			}
		}
		sharedCatalog, err := loadSharedTestCatalog(sharedPath, workbuddy.policy)
		if err != nil {
			return err
		}
		tokenValidator = &selfServiceValidator{next: trusted, issuer: issuer, provision: func(ctx context.Context, subject, tenant string) error {
			return provisionSelfServiceGrant(ctx, db, issuer, subject, tenant, auditKey, func(ctx context.Context, tx *gorm.DB) error {
				_, err := seedSyntheticForSubject(ctx, tx, vault, workbuddy.policy, issuer, subject, tenant, templateID, "self-service", auditKey)
				return err
			}, func(ctx context.Context, tx *gorm.DB) error {
				if !sharedEnabled {
					return nil
				}
				return provisionSharedTestSources(ctx, tx, vault, issuer, subject, tenant, auditKey, sharedCatalog)
			})
		}}
	}
	if strings.TrimSpace(cfg.MCP.Transport) == config.MCPTransportStreamableHTTP {
		// The remote entrance gets the same security budgets as the HTTP API:
		// per-client rate limiting from the shared config, plus body and
		// concurrency caps so one client cannot exhaust the gateway before
		// authentication runs (#185, #186).
		rateLimiter := middleware.NewRateLimiter(middleware.RateLimiterConfig{
			RPM:             cfg.Security.RateLimitPerMinute,
			Burst:           cfg.Security.RateLimitBurst,
			CleanupInterval: 5 * time.Minute,
		})
		limits := mcp.RemoteLimits{
			MaxBodyBytes:  cfg.Server.MaxRequestBodyBytes,
			MaxConcurrent: cfg.MCP.MaxConcurrentRequests,
		}
		log.Printf("Remote MCP entrance budgets: body %d bytes, %d concurrent requests, rate %d/min",
			limits.EffectiveBodyBytes(), limits.EffectiveConcurrent(), cfg.Security.RateLimitPerMinute)
		var handler http.Handler
		if enterpriseRoute != nil {
			handler = mcpServer.StreamableHTTPHandlerWithEnterpriseRoute(tokenValidator, rateLimiter, limits, enterpriseRoute)
		} else if routing == nil {
			handler = mcpServer.StreamableHTTPHandlerWithLimits(tokenValidator, rateLimiter, limits)
		} else {
			routedTransport, err = mcp.NewOwnerTransport(mcp.OwnerTransportOptions{
				Owner: routing, TTL: cfg.MCP.RoutedSessionTTL(), MaxSessions: cfg.MCP.RoutedSessionCapacity(),
				BeginInitialize: queryOwner.BeginInitialization,
				BindSession:     replicarouting.WithTransportSession,
				EndSession: func(sessionID string) {
					paginationService.EndTransportSession(sessionID)
					streamingService.EndTransportSession(sessionID)
				},
			})
			if err != nil {
				return fmt.Errorf("failed to initialize routed MCP sessions: %w", err)
			}
			handler = mcpServer.StreamableHTTPHandlerWithOwnerAdmin(
				tokenValidator, rateLimiter, limits, routedTransport, queryOwner, cfg.Routing.PolicyRevision, tablePolicyManager,
			)
		}
		if workbuddy != nil || enterprise != nil {
			handler = mcp.StrictTenantHTTPHandler(handler)
		}
		var discovery func(http.Handler) http.Handler
		if resource := os.Getenv("DATA_FABRIC_MCP_OAUTH_RESOURCE"); resource != "" {
			if !strings.EqualFold(cfg.MCP.AuthMode, config.MCPAuthModeOIDC) {
				return errors.New("OAuth discovery requires OIDC authentication")
			}
			metadata, e := mcp.NewProtectedResourceMetadata(resource, cfg.MCP.OIDCIssuer, cfg.MCP.OIDCAudience)
			if e != nil {
				return e
			}
			discovery = metadata.Wrap
		}
		return serveMCPHTTP(cfg, handler, streamingService, auditStore, queryOwner, func(stop func()) {
			stopStreaming = stop
		}, workbuddy != nil && workbuddy.bridge, onboardingOverlay, discovery)
	}

	stopStreaming = startStreamingMaintenance(context.Background(), streamingService)
	stopAuditCleanup := startAuditRetentionMaintenance(context.Background(), auditStore)
	defer stopAuditCleanup()
	log.Println("Starting MCP server with transport: stdio")
	return mcpServer.StartStdio()
}

// workbuddyHTTPOverlay guards the shared MCP and onboarding mux before
// either the direct listener or same-process tunnel bridge sees a request.
func workbuddyHTTPOverlay(next, onboarding http.Handler, guard func(http.Handler) http.Handler) http.Handler {
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/onboarding/") {
			onboarding.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
	return guard(mux)
}

func newMCPTokenValidator(ctx context.Context, cfg *config.Config) (mcp.MCPTokenValidator, error) {
	if cfg == nil {
		return nil, fmt.Errorf("configuration is required")
	}
	if cfg.MCP.OIDCLegacyAudience != "" && !strings.EqualFold(strings.TrimSpace(cfg.MCP.AuthMode), config.MCPAuthModeOIDC) {
		return nil, errors.New("legacy MCP audience requires OIDC authentication")
	}
	if strings.EqualFold(strings.TrimSpace(cfg.MCP.AuthMode), config.MCPAuthModeOIDC) {
		if cfg.MCP.OIDCLegacyAudience != "" && (os.Getenv("DATA_FABRIC_MCP_OAUTH_RESOURCE") == "" || os.Getenv("DATA_FABRIC_MCP_OAUTH_RESOURCE") != cfg.MCP.OIDCAudience) {
			return nil, errors.New("legacy MCP audience requires discovery with the primary audience equal to the resource URI")
		}
		oidcConfig := security.OIDCTokenConfig{
			Issuer:              cfg.MCP.OIDCIssuer,
			Audience:            cfg.MCP.OIDCAudience,
			LegacyAudience:      cfg.MCP.OIDCLegacyAudience,
			RequiredScopes:      strings.Fields(cfg.MCP.OIDCRequiredScopes),
			ScopeClaim:          cfg.MCP.OIDCScopeClaim,
			TenantClaim:         cfg.MCP.OIDCTenantClaim,
			RolesClaim:          cfg.MCP.OIDCRolesClaim,
			UsernameClaim:       cfg.MCP.OIDCUsernameClaim,
			JWKSRefreshInterval: cfg.MCP.OIDCJWKSRefreshInterval,
		}
		return security.NewOIDCTokenValidator(ctx, oidcConfig)
	}
	return security.NewJWTManager(cfg.Security.JWTSecret, cfg.Security.JWTExpiration, cfg.Security.LocalJWTRequireRealm), nil
}

func observeMCPHTTP(handler http.Handler) http.Handler {
	router := gin.New()
	router.Use(middleware.AccessLog(log.Writer()), middleware.Recovery(log.Writer()), middleware.PrometheusMiddleware())
	for _, path := range []string{"/mcp", "/internal/replica", "/internal/replica/drain", "/metrics"} {
		router.Any(path, gin.WrapH(handler))
	}
	router.NoRoute(gin.WrapH(handler))
	return router
}

func serveMCPHTTP(cfg *config.Config, handler http.Handler, streamingService service.StreamingService, auditStore *auditlog.Store, queryOwner *unifiedservice.OwnerLifecycle, setMaintenanceStop func(func()), enableBridge bool, outer ...func(http.Handler) http.Handler) error {
	middleware.InitMetrics()
	handler = observeMCPHTTP(handler)
	for _, wrap := range outer {
		if wrap != nil {
			handler = wrap(handler)
		}
	}
	server := &http.Server{
		Addr:              cfg.MCP.Address,
		Handler:           handler,
		ReadHeaderTimeout: cfg.Server.ReadHeaderTimeout,
		ReadTimeout:       cfg.Server.ReadTimeout,
		IdleTimeout:       cfg.Server.IdleTimeout,
		// WriteTimeout stays unset: streamable-HTTP responses may be SSE
		// streams held open beyond any fixed write deadline.
	}
	listener, err := net.Listen("tcp", cfg.MCP.Address)
	if err != nil {
		return fmt.Errorf("failed to bind MCP HTTP listener: %w", err)
	}
	defer listener.Close()
	var bridgeServer *http.Server
	var bridgeResult <-chan error
	if enableBridge {
		listener, err := net.Listen("tcp", ":8082")
		if err != nil {
			return fmt.Errorf("failed to start WorkBuddy tunnel bridge: %w", err)
		}
		bridgeServer = &http.Server{Handler: tunnelbridge.Handler(handler), ReadHeaderTimeout: cfg.Server.ReadHeaderTimeout, ReadTimeout: cfg.Server.ReadTimeout, IdleTimeout: cfg.Server.IdleTimeout}
		result := make(chan error, 1)
		bridgeResult = result
		go func() { result <- bridgeServer.Serve(listener) }()
		defer bridgeServer.Close()
	}
	serverCtx, stopServer := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopServer()
	stopStreaming := startStreamingMaintenance(serverCtx, streamingService)
	if setMaintenanceStop != nil {
		setMaintenanceStop(stopStreaming)
	}
	stopAuditCleanup := startAuditRetentionMaintenance(serverCtx, auditStore)
	defer stopAuditCleanup()

	listenResult := make(chan error, 1)
	go func() {
		if cfg.MCP.TLSCertFile != "" {
			listenResult <- server.ServeTLS(listener, cfg.MCP.TLSCertFile, cfg.MCP.TLSKeyFile)
			return
		}
		listenResult <- server.Serve(listener)
	}()

	if cfg.MCP.TLSCertFile != "" {
		log.Printf("MCP Streamable HTTP listening with TLS on %s/mcp", cfg.MCP.Address)
	} else {
		log.Printf("MCP Streamable HTTP listening on %s/mcp; terminate TLS at an HTTPS reverse proxy", cfg.MCP.Address)
	}

	select {
	case err := <-listenResult:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("failed to start MCP HTTP server: %w", err)
		}
		return nil
	case err := <-bridgeResult:
		_ = server.Close()
		<-listenResult
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("WorkBuddy tunnel bridge stopped: %w", err)
		}
		return errors.New("WorkBuddy tunnel bridge stopped unexpectedly")
	case <-serverCtx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		if bridgeServer != nil {
			_ = bridgeServer.Shutdown(shutdownCtx)
		}
		shutdownErr := server.Shutdown(shutdownCtx)
		cancel()
		listenErr := <-listenResult
		if shutdownErr != nil {
			_ = server.Close()
			return fmt.Errorf("failed to shut down MCP HTTP server: %w", shutdownErr)
		}
		if listenErr != nil && !errors.Is(listenErr, http.ErrServerClosed) {
			return fmt.Errorf("failed to stop MCP HTTP server: %w", listenErr)
		}
		return nil
	}
}

func newSQLTranslationManager(cfg *config.Config) (*sql_translator.SQLTranslationManager, error) {
	c := cfg.SQLTranslation
	options := sql_translator.SQLTranslationRuntimeOptionsFromConfig(
		c.Enabled, c.PythonPath, c.ScriptPath, c.PythonModulePath,
		c.Timeout, c.MaxConcurrent, c.MaxSQLBytes, c.MaxOutputBytes,
	)
	manager := sql_translator.NewRuntimeSQLTranslationManager(options)
	if err := manager.ValidateRuntime(); err != nil {
		return nil, fmt.Errorf("SQL translation runtime validation failed: %w", err)
	}
	return manager, nil
}
