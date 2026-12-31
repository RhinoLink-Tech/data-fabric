package middleware

import (
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// PrometheusMetrics holds all Prometheus metrics. Labels use bounded values:
// route templates, request methods, execution modes, result status, and the
// repository's finite database type list. Data source IDs and raw paths are
// intentionally not exported as labels.
type PrometheusMetrics struct {
	HttpRequestsTotal   *prometheus.CounterVec
	HttpRequestDuration *prometheus.HistogramVec
	HttpRequestSize     *prometheus.HistogramVec
	HttpResponseSize    *prometheus.HistogramVec

	QueryTotal                          *prometheus.CounterVec
	QueryDuration                       *prometheus.HistogramVec
	QueryRowsRead                       *prometheus.CounterVec
	QueryErrors                         *prometheus.CounterVec
	LogicalQueryOutcomes                *prometheus.CounterVec
	LogicalQueryDuration                *prometheus.HistogramVec
	LogicalQueryRowsReturned            *prometheus.CounterVec
	LogicalQueryBatches                 *prometheus.CounterVec
	QueryAdmissionRejections            *prometheus.CounterVec
	QueryAdmissionActiveReservations    prometheus.Gauge
	QueryAdmissionMaxReservations       prometheus.Gauge
	AuditPersistenceFailures            *prometheus.CounterVec
	ManagedTablePolicyStatus            *prometheus.GaugeVec
	ManagedTablePolicyLastSyncTimestamp prometheus.Gauge
	ManagedTablePolicySyncFailures      prometheus.Counter

	ConnectionPoolActive *prometheus.GaugeVec
	ConnectionPoolIdle   *prometheus.GaugeVec
	ConnectionPoolWait   *prometheus.HistogramVec

	DataSourceHealth *prometheus.GaugeVec
	DataSourceUp     *prometheus.GaugeVec

	ActiveStreams  *prometheus.GaugeVec
	StreamRowsSent *prometheus.CounterVec
	StreamDuration *prometheus.HistogramVec

	TokenRotations      *prometheus.CounterVec
	TokenRotationErrors *prometheus.CounterVec
}

var (
	metrics              *PrometheusMetrics
	metricsOnce          sync.Once
	policyStatusMu       sync.RWMutex
	policyStatusProvider func() ManagedTablePolicyStatus

	queryAdmissionCapacityMu       sync.RWMutex
	queryAdmissionCapacityProvider func() (activeReservations, maxReservations int)
)

// ManagedTablePolicyStatus contains the bounded, non-sensitive policy state
// needed to refresh scrape-time gauges.
type ManagedTablePolicyStatus struct {
	Configured bool
	Fresh      bool
	LastSync   time.Time
}

// SetManagedTablePolicyStatusProvider supplies the local policy manager state
// used by PrometheusHandler. A nil provider means managed policy is unconfigured.
func SetManagedTablePolicyStatusProvider(provider func() ManagedTablePolicyStatus) {
	policyStatusMu.Lock()
	policyStatusProvider = provider
	policyStatusMu.Unlock()
}

// SetQueryAdmissionCapacityProvider supplies a live process-local limiter
// snapshot used to refresh the active and configured reservation gauges at
// scrape time. A nil provider reports zero values.
func SetQueryAdmissionCapacityProvider(provider func() (activeReservations, maxReservations int)) {
	queryAdmissionCapacityMu.Lock()
	queryAdmissionCapacityProvider = provider
	queryAdmissionCapacityMu.Unlock()
}

// InitMetrics initializes and registers Prometheus metrics once per process.
func InitMetrics() {
	metricsOnce.Do(func() {
		metrics = &PrometheusMetrics{
			HttpRequestsTotal: promauto.NewCounterVec(
				prometheus.CounterOpts{
					Name: "data_fabric_http_requests_total",
					Help: "Total number of HTTP requests",
				},
				[]string{"method", "endpoint", "status"},
			),
			HttpRequestDuration: promauto.NewHistogramVec(
				prometheus.HistogramOpts{
					Name:    "data_fabric_http_request_duration_seconds",
					Help:    "HTTP request latency in seconds",
					Buckets: prometheus.DefBuckets,
				},
				[]string{"method", "endpoint"},
			),
			HttpRequestSize: promauto.NewHistogramVec(
				prometheus.HistogramOpts{
					Name:    "data_fabric_http_request_size_bytes",
					Help:    "HTTP request size in bytes",
					Buckets: []float64{100, 1000, 10000, 100000, 1000000},
				},
				[]string{"method", "endpoint"},
			),
			HttpResponseSize: promauto.NewHistogramVec(
				prometheus.HistogramOpts{
					Name:    "data_fabric_http_response_size_bytes",
					Help:    "HTTP response size in bytes",
					Buckets: []float64{100, 1000, 10000, 100000, 1000000},
				},
				[]string{"method", "endpoint"},
			),
			QueryTotal: promauto.NewCounterVec(
				prometheus.CounterOpts{
					Name: "data_fabric_query_total",
					Help: "Number of initial query executions",
				},
				[]string{"execution_mode", "status"},
			),
			QueryDuration: promauto.NewHistogramVec(
				prometheus.HistogramOpts{
					Name:    "data_fabric_query_duration_seconds",
					Help:    "Initial query execution time in seconds",
					Buckets: prometheus.DefBuckets,
				},
				[]string{"execution_mode"},
			),
			QueryRowsRead: promauto.NewCounterVec(
				prometheus.CounterOpts{
					Name: "data_fabric_query_rows_read_total",
					Help: "Rows returned in initial query batches",
				},
				[]string{"execution_mode"},
			),
			QueryErrors: promauto.NewCounterVec(
				prometheus.CounterOpts{
					Name: "data_fabric_query_errors_total",
					Help: "Number of failed initial query executions by bounded error category",
				},
				[]string{"execution_mode", "error_type"},
			),
			LogicalQueryOutcomes: promauto.NewCounterVec(
				prometheus.CounterOpts{
					Name: "data_fabric_logical_query_outcomes_total",
					Help: "Terminal outcomes for logical queries across their initial and continuation batches",
				},
				[]string{"execution_mode", "outcome"},
			),
			LogicalQueryDuration: promauto.NewHistogramVec(
				prometheus.HistogramOpts{
					Name:    "data_fabric_logical_query_duration_seconds",
					Help:    "Elapsed time from initial query execution until its observed terminal outcome",
					Buckets: prometheus.DefBuckets,
				},
				[]string{"execution_mode", "outcome"},
			),
			LogicalQueryRowsReturned: promauto.NewCounterVec(
				prometheus.CounterOpts{
					Name: "data_fabric_logical_query_rows_returned_total",
					Help: "Rows returned before the observed logical-query outcome; values may be incomplete for tracking_overflow",
				},
				[]string{"execution_mode", "outcome"},
			),
			LogicalQueryBatches: promauto.NewCounterVec(
				prometheus.CounterOpts{
					Name: "data_fabric_logical_query_batches_total",
					Help: "Successful batches returned across logical query lifecycles",
				},
				[]string{"execution_mode", "outcome"},
			),
			QueryAdmissionRejections: promauto.NewCounterVec(
				prometheus.CounterOpts{
					Name: "data_fabric_query_admission_rejections_total",
					Help: "Number of query requests rejected by process-local admission limits",
				},
				[]string{"reason"},
			),
			QueryAdmissionActiveReservations: promauto.NewGauge(
				prometheus.GaugeOpts{
					Name: "data_fabric_query_admission_active_reservations",
					Help: "Current process-local query admission reservations, refreshed at scrape time",
				},
			),
			QueryAdmissionMaxReservations: promauto.NewGauge(
				prometheus.GaugeOpts{
					Name: "data_fabric_query_admission_max_reservations",
					Help: "Configured process-local maximum query admission reservations",
				},
			),
			AuditPersistenceFailures: promauto.NewCounterVec(
				prometheus.CounterOpts{
					Name: "data_fabric_audit_persist_failures_total",
					Help: "Number of attempted audit event writes that failed",
				},
				[]string{"transport"},
			),
			ManagedTablePolicyStatus: promauto.NewGaugeVec(
				prometheus.GaugeOpts{
					Name: "data_fabric_managed_table_policy_status",
					Help: "Managed table policy state; exactly one bounded state label is 1 (fresh, stale, or unconfigured)",
				},
				[]string{"state"},
			),
			ManagedTablePolicyLastSyncTimestamp: promauto.NewGauge(
				prometheus.GaugeOpts{
					Name: "data_fabric_managed_table_policy_last_sync_timestamp_seconds",
					Help: "Unix timestamp of the last successful managed table policy synchronization, or 0 when unconfigured or never synchronized",
				},
			),
			ManagedTablePolicySyncFailures: promauto.NewCounter(
				prometheus.CounterOpts{
					Name: "data_fabric_managed_table_policy_sync_failures_total",
					Help: "Managed table policy synchronization attempts that failed",
				},
			),
			ConnectionPoolActive: promauto.NewGaugeVec(
				prometheus.GaugeOpts{
					Name: "data_fabric_connection_pool_active",
					Help: "Number of active connections in the pool",
				},
				[]string{"database_type"},
			),
			ConnectionPoolIdle: promauto.NewGaugeVec(
				prometheus.GaugeOpts{
					Name: "data_fabric_connection_pool_idle",
					Help: "Number of idle connections in the pool",
				},
				[]string{"database_type"},
			),
			ConnectionPoolWait: promauto.NewHistogramVec(
				prometheus.HistogramOpts{
					Name:    "data_fabric_connection_pool_wait_seconds",
					Help:    "Time spent waiting for a connection from the pool",
					Buckets: prometheus.DefBuckets,
				},
				[]string{"database_type"},
			),
			DataSourceHealth: promauto.NewGaugeVec(
				prometheus.GaugeOpts{
					Name: "data_fabric_datasource_health",
					Help: "Data source health status (1=healthy, 0=unhealthy)",
				},
				[]string{"database_type"},
			),
			DataSourceUp: promauto.NewGaugeVec(
				prometheus.GaugeOpts{
					Name: "data_fabric_datasource_up",
					Help: "Whether a data source type is up (1=up, 0=down)",
				},
				[]string{"database_type"},
			),
			ActiveStreams: promauto.NewGaugeVec(
				prometheus.GaugeOpts{
					Name: "data_fabric_streaming_active",
					Help: "Number of active streaming queries",
				},
				[]string{"database_type"},
			),
			StreamRowsSent: promauto.NewCounterVec(
				prometheus.CounterOpts{
					Name: "data_fabric_streaming_rows_sent_total",
					Help: "Number of rows sent via streaming",
				},
				[]string{"database_type"},
			),
			StreamDuration: promauto.NewHistogramVec(
				prometheus.HistogramOpts{
					Name:    "data_fabric_streaming_duration_seconds",
					Help:    "Streaming query duration in seconds",
					Buckets: prometheus.DefBuckets,
				},
				[]string{"database_type"},
			),
			TokenRotations: promauto.NewCounterVec(
				prometheus.CounterOpts{
					Name: "data_fabric_token_rotations_total",
					Help: "Total number of token rotations",
				},
				[]string{"database_type"},
			),
			TokenRotationErrors: promauto.NewCounterVec(
				prometheus.CounterOpts{
					Name: "data_fabric_token_rotation_errors_total",
					Help: "Number of token rotation failures",
				},
				[]string{"database_type"},
			),
		}
		for _, state := range []string{"fresh", "stale", "unconfigured"} {
			metrics.ManagedTablePolicyStatus.WithLabelValues(state).Set(0)
		}
	})
}

// GetMetrics returns the initialized metrics.
func GetMetrics() *PrometheusMetrics {
	return metrics
}

// PrometheusHandler returns the default Prometheus registry scrape handler.
func PrometheusHandler() http.Handler {
	handler := promhttp.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		refreshManagedTablePolicyMetrics()
		refreshQueryAdmissionCapacityMetrics()
		handler.ServeHTTP(w, r)
	})
}

func refreshQueryAdmissionCapacityMetrics() {
	if metrics == nil {
		return
	}
	queryAdmissionCapacityMu.RLock()
	provider := queryAdmissionCapacityProvider
	queryAdmissionCapacityMu.RUnlock()

	active, limit := 0, 0
	if provider != nil {
		active, limit = provider()
	}
	if active < 0 {
		active = 0
	}
	if limit < 0 {
		limit = 0
	}
	metrics.QueryAdmissionActiveReservations.Set(float64(active))
	metrics.QueryAdmissionMaxReservations.Set(float64(limit))
}

func refreshManagedTablePolicyMetrics() {
	if metrics == nil {
		return
	}
	policyStatusMu.RLock()
	provider := policyStatusProvider
	policyStatusMu.RUnlock()
	status := ManagedTablePolicyStatus{}
	if provider != nil {
		status = provider()
	}
	state := "unconfigured"
	if status.Configured {
		state = "stale"
		if status.Fresh {
			state = "fresh"
		}
	}
	for _, candidate := range []string{"fresh", "stale", "unconfigured"} {
		value := 0.0
		if candidate == state {
			value = 1
		}
		metrics.ManagedTablePolicyStatus.WithLabelValues(candidate).Set(value)
	}
	lastSync := 0.0
	if !status.LastSync.IsZero() {
		lastSync = float64(status.LastSync.UnixNano()) / float64(time.Second)
	}
	metrics.ManagedTablePolicyLastSyncTimestamp.Set(lastSync)
}

// RecordManagedTablePolicySyncFailure records one failed refresh attempt.
func RecordManagedTablePolicySyncFailure() {
	if metrics == nil {
		return
	}
	metrics.ManagedTablePolicySyncFailures.Inc()
}

// PrometheusMiddleware records one HTTP observation per completed request.
func PrometheusMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if metrics == nil {
			c.Next()
			return
		}

		started := time.Now()
		c.Next()

		method := normalizeHTTPMethod(c.Request.Method)
		endpoint := c.FullPath()
		if endpoint == "" {
			endpoint = "unmatched"
		}
		status := strconv.Itoa(c.Writer.Status())
		duration := time.Since(started).Seconds()

		metrics.HttpRequestsTotal.WithLabelValues(method, endpoint, status).Inc()
		metrics.HttpRequestDuration.WithLabelValues(method, endpoint).Observe(duration)
		if c.Request.ContentLength > 0 {
			metrics.HttpRequestSize.WithLabelValues(method, endpoint).Observe(float64(c.Request.ContentLength))
		}
		if c.Writer.Size() > 0 {
			metrics.HttpResponseSize.WithLabelValues(method, endpoint).Observe(float64(c.Writer.Size()))
		}
	}
}

// RecordQueryMetrics records one initial query execution. Continuation batches
// are covered by HTTP request metrics but do not increment the query counter.
func RecordQueryMetrics(executionMode, status string, duration time.Duration, rowsRead int64) {
	if metrics == nil {
		return
	}

	executionMode = normalizeExecutionMode(executionMode)
	status = normalizeQueryStatus(status)
	metrics.QueryTotal.WithLabelValues(executionMode, status).Inc()
	metrics.QueryDuration.WithLabelValues(executionMode).Observe(duration.Seconds())
	if status == "success" && rowsRead > 0 {
		metrics.QueryRowsRead.WithLabelValues(executionMode).Add(float64(rowsRead))
	}
}

// RecordLogicalQueryMetrics records a terminal observation for one query result
// across its initial request and all successful continuation batches. The
// outcome and execution mode are normalized to fixed label sets.
func RecordLogicalQueryMetrics(executionMode, outcome string, duration time.Duration, rowsReturned, batches int64) {
	if metrics == nil {
		return
	}
	executionMode = normalizeExecutionMode(executionMode)
	outcome = normalizeLogicalQueryOutcome(outcome)
	if duration < 0 {
		duration = 0
	}
	labels := []string{executionMode, outcome}
	metrics.LogicalQueryOutcomes.WithLabelValues(labels...).Inc()
	metrics.LogicalQueryDuration.WithLabelValues(labels...).Observe(duration.Seconds())
	if rowsReturned > 0 {
		metrics.LogicalQueryRowsReturned.WithLabelValues(labels...).Add(float64(rowsReturned))
	}
	if batches > 0 {
		metrics.LogicalQueryBatches.WithLabelValues(labels...).Add(float64(batches))
	}
}

// RecordQueryError records a failed query using a bounded category label.
func RecordQueryError(executionMode, errorType string) {
	if metrics == nil {
		return
	}
	metrics.QueryErrors.WithLabelValues(normalizeExecutionMode(executionMode), normalizeQueryErrorType(errorType)).Inc()
}

// RecordQueryAdmissionRejection records a quota rejection with a bounded reason label.
func RecordQueryAdmissionRejection(reason string) {
	if metrics == nil {
		return
	}
	metrics.QueryAdmissionRejections.WithLabelValues(normalizeQueryAdmissionReason(reason)).Inc()
}

// RecordAuditPersistenceFailure records an attempted audit write failure using
// a bounded transport label. It does not imply that auditing was enabled for
// requests where no recorder was configured.
func RecordAuditPersistenceFailure(transport string) {
	if metrics == nil {
		return
	}
	metrics.AuditPersistenceFailures.WithLabelValues(AuditTransportLabel(transport)).Inc()
}

// UpdateConnectionPoolMetrics updates aggregate connection pool gauges by driver type.
func UpdateConnectionPoolMetrics(_ string, databaseType string, active, idle int) {
	if metrics == nil {
		return
	}
	databaseType = normalizeDatabaseType(databaseType)
	metrics.ConnectionPoolActive.WithLabelValues(databaseType).Set(float64(active))
	metrics.ConnectionPoolIdle.WithLabelValues(databaseType).Set(float64(idle))
}

// UpdateDataSourceHealth updates aggregate data source health gauges by driver type.
func UpdateDataSourceHealth(_ string, databaseType string, healthy, up bool) {
	if metrics == nil {
		return
	}
	databaseType = normalizeDatabaseType(databaseType)
	healthValue := 0.0
	if healthy {
		healthValue = 1.0
	}
	metrics.DataSourceHealth.WithLabelValues(databaseType).Set(healthValue)

	upValue := 0.0
	if up {
		upValue = 1.0
	}
	metrics.DataSourceUp.WithLabelValues(databaseType).Set(upValue)
}

// UpdateStreamingMetrics updates aggregate streaming metrics by driver type.
func UpdateStreamingMetrics(_ string, databaseType string, activeStreams int, rowsSent int64, duration time.Duration) {
	if metrics == nil {
		return
	}
	databaseType = normalizeDatabaseType(databaseType)
	metrics.ActiveStreams.WithLabelValues(databaseType).Set(float64(activeStreams))
	metrics.StreamRowsSent.WithLabelValues(databaseType).Add(float64(rowsSent))
	metrics.StreamDuration.WithLabelValues(databaseType).Observe(duration.Seconds())
}

// RecordTokenRotation records a token rotation event by driver type.
func RecordTokenRotation(_ string, databaseType string, success bool) {
	if metrics == nil {
		return
	}
	databaseType = normalizeDatabaseType(databaseType)
	if success {
		metrics.TokenRotations.WithLabelValues(databaseType).Inc()
	} else {
		metrics.TokenRotationErrors.WithLabelValues(databaseType).Inc()
	}
}

func normalizeHTTPMethod(method string) string {
	switch method {
	case http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch,
		http.MethodHead, http.MethodOptions, http.MethodConnect, http.MethodTrace:
		return method
	default:
		return "OTHER"
	}
}

func normalizeExecutionMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "auto":
		return "auto"
	case "pagination":
		return "pagination"
	case "streaming":
		return "streaming"
	default:
		return "other"
	}
}

func normalizeQueryStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "success":
		return "success"
	case "error":
		return "error"
	default:
		return "other"
	}
}

func normalizeLogicalQueryOutcome(outcome string) string {
	switch strings.ToLower(strings.TrimSpace(outcome)) {
	case "success", "budget_duration", "budget_result", "canceled", "timeout",
		"session_expired", "owner_unavailable", "backend_error", "authorization_denied",
		"admission_rejected", "request_error", "tracking_overflow":
		return strings.ToLower(strings.TrimSpace(outcome))
	default:
		return "other"
	}
}

func normalizeQueryErrorType(errorType string) string {
	switch strings.ToLower(strings.TrimSpace(errorType)) {
	case "execution_error":
		return "execution_error"
	case "timeout":
		return "timeout"
	case "canceled":
		return "canceled"
	case "validation":
		return "validation"
	case "access_denied":
		return "access_denied"
	default:
		return "other"
	}
}

func normalizeQueryAdmissionReason(reason string) string {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "concurrency_limit":
		return "concurrency_limit"
	case "request_rate_limit":
		return "request_rate_limit"
	default:
		return "other"
	}
}

// AuditTransportLabel bounds transport names in both metrics and write gap reports.
func AuditTransportLabel(transport string) string {
	switch strings.ToLower(strings.TrimSpace(transport)) {
	case "rest":
		return "rest"
	case "mcp-http":
		return "mcp-http"
	case "mcp-stdio", "stdio":
		return "mcp-stdio"
	default:
		return "other"
	}
}

func normalizeDatabaseType(databaseType string) string {
	databaseType = strings.TrimSpace(databaseType)
	if model.IsValidDatabaseType(databaseType) {
		return databaseType
	}
	return "other"
}
