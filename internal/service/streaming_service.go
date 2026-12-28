package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/auditlog"
	"github.com/RhinoLink-Tech/data-fabric/internal/database"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/replicarouting"
	"github.com/RhinoLink-Tech/data-fabric/internal/repository"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/RhinoLink-Tech/data-fabric/internal/sqlanalysis"
	"github.com/RhinoLink-Tech/data-fabric/internal/utils"
	"github.com/RhinoLink-Tech/data-fabric/internal/utils/sql_translator"
	"github.com/google/uuid"
)

type StreamingService interface {
	LiveSessionCount(now time.Time) int
	EndTransportSession(sessionID string)
	//ExecuteQuery(ctx context.Context, req *model.QueryRequest) (*model.QueryResponse, error)
	//ValidateQuery(ctx context.Context, req *model.QueryRequest) error
	//GetQueryStats(ctx context.Context) (*model.QueryStats, error)
	FetchWithStreaming(ctx context.Context, caller *security.Caller, req *model.FetchQueryRequest) (*model.FetchQueryResponse, error)
	FetchNextBatchWithStreaming(ctx context.Context, caller *security.Caller, queryID, slug, token string, batchSize int) (*model.FetchQueryResponse, error)
	// Start cleanup using the owning server's context, and close active streams
	// after that context ends.
	StartCleanupRoutine(ctx context.Context, interval time.Duration)
	Shutdown() error
}

func (ss *streamingService) translateSQLIfNeeded(ctx context.Context, sql, sourceDialect, targetDialect string) (string, error) {
	if sourceDialect == "" || strings.EqualFold(sourceDialect, targetDialect) {
		return sql, nil
	}
	if ss.sqlTranslator == nil {
		return "", fmt.Errorf("SQL translator is not configured")
	}
	return ss.sqlTranslator.TranslateQueryContext(ctx, sql, sourceDialect, targetDialect)
}

// StreamingSession represents a streaming query session for batch fetching
type StreamingSession struct {
	QueryID          string
	Slug             string
	Token            string
	creator          querySessionPrincipal
	DataSourceID     string
	SQL              string
	Tables           []sqlanalysis.TableReference
	rowGuard         security.RowGuard
	accessRequestID  string
	Type             int
	BatchSize        int
	CountMode        model.QueryCountMode
	Cursor           interface{} // Cursor for pagination
	TotalRows        int64
	FetchedRows      int64
	Columns          []model.ColumnInfo
	Entries          []*[]interface{}
	CreatedAt        time.Time
	ExpiresAt        time.Time
	continuationLock sessionContinuationLock
	budget           queryBudgetState
	StreamID         string // Associated stream ID
}

// StreamingSessionManager manages streaming query sessions
type StreamingSessionManager struct {
	sessions map[string]*StreamingSession
	mutex    sync.RWMutex
	ttl      time.Duration
}

// NewStreamingSessionManager creates a new streaming session manager
func NewStreamingSessionManager() *StreamingSessionManager {
	return newStreamingSessionManager(defaultQuerySessionTTL)
}

func newStreamingSessionManager(ttl time.Duration) *StreamingSessionManager {
	return &StreamingSessionManager{
		sessions: make(map[string]*StreamingSession),
		ttl:      ttl,
	}
}

// Store stores a streaming session
func (sm *StreamingSessionManager) Store(session *StreamingSession) {
	sm.mutex.Lock()
	defer sm.mutex.Unlock()

	sm.sessions[session.QueryID] = session
}

// Get retrieves a streaming session
func (sm *StreamingSessionManager) Get(queryID string) (*StreamingSession, error) {
	sm.mutex.RLock()
	defer sm.mutex.RUnlock()

	session, exists := sm.sessions[queryID]
	if !exists {
		return nil, fmt.Errorf("session not found")
	}

	// Check if session is expired
	if time.Now().After(session.ExpiresAt) {
		return nil, fmt.Errorf("session expired")
	}

	return session, nil
}

// getAndLock obtains a session and serializes its continuation-token state.
// Rechecking the map after acquiring the session lock handles concurrent
// session expiry or deletion between the initial lookup and lock acquisition.
func (sm *StreamingSessionManager) getAndLock(ctx context.Context, queryID string) (*StreamingSession, error) {
	session, err := sm.Get(queryID)
	if err != nil {
		return nil, ErrQuerySessionUnavailable
	}
	if err := session.continuationLock.Lock(ctx); err != nil {
		return nil, err
	}

	current, err := sm.Get(queryID)
	if err != nil || current != session {
		session.continuationLock.Unlock()
		return nil, ErrQuerySessionUnavailable
	}
	return session, nil
}

func (session *StreamingSession) validateToken(slug, token string) error {
	return validateContinuationToken(session.Slug, session.Token, slug, token)
}

// Delete removes a streaming session
func (sm *StreamingSessionManager) Delete(queryID string) {
	sm.mutex.Lock()
	defer sm.mutex.Unlock()

	delete(sm.sessions, queryID)
}

func (sm *StreamingSessionManager) DeleteByStreamID(streamID string) {
	sm.mutex.Lock()
	defer sm.mutex.Unlock()

	for queryID, session := range sm.sessions {
		if session.StreamID == streamID {
			delete(sm.sessions, queryID)
		}
	}
}

func (sm *StreamingSessionManager) expiredSessions(now time.Time) []*StreamingSession {
	sm.mutex.RLock()
	defer sm.mutex.RUnlock()

	expired := make([]*StreamingSession, 0)
	for _, session := range sm.sessions {
		if now.After(session.ExpiresAt) {
			expired = append(expired, session)
		}
	}
	return expired
}

func (sm *StreamingSessionManager) isCurrent(session *StreamingSession) bool {
	sm.mutex.RLock()
	defer sm.mutex.RUnlock()
	return sm.sessions[session.QueryID] == session
}

func (sm *StreamingSessionManager) deleteIfCurrent(session *StreamingSession) bool {
	sm.mutex.Lock()
	defer sm.mutex.Unlock()

	if sm.sessions[session.QueryID] != session {
		return false
	}
	delete(sm.sessions, session.QueryID)
	return true
}

type streamingService struct {
	datasourceRepo          repository.DataSourceRepository
	connPool                *database.ConnectionPool
	activeStreams           map[string]*ActiveStream
	streamsMutex            sync.RWMutex
	admissionLimiter        *QueryAdmissionLimiter
	admissionInit           sync.Once
	streamTimeout           time.Duration
	budgetLimits            QueryBudgetLimits
	streamingSessionManager *StreamingSessionManager
	sqlValidator            *security.SQLValidator
	sqlTranslator           *sql_translator.SQLTranslationManager
	tableAuthorizer         *security.TableAuthorizer
	stats                   *QueryStatsTracker
}

// ActiveStream represents an active streaming query
type ActiveStream struct {
	ID               string
	DataSourceID     string
	DatabaseType     model.DatabaseType
	Rows             *sql.Rows
	querySQL         string
	Columns          []model.ColumnInfo
	Tables           []sqlanalysis.TableReference
	rowGuard         security.RowGuard
	accessRequestID  string
	StartedAt        time.Time
	Deadline         time.Time
	LastActivityAt   time.Time
	RowsSent         int64
	pending          []interface{} // one row of no-count lookahead, protected by mutex
	BytesSent        int64
	CancelFunc       context.CancelFunc
	releaseAdmission func()
	mutex            sync.Mutex
	activityMutex    sync.Mutex
}

func (stream *ActiveStream) touch(at time.Time) {
	stream.activityMutex.Lock()
	stream.LastActivityAt = at
	stream.activityMutex.Unlock()
}

func (stream *ActiveStream) lastActivity() time.Time {
	stream.activityMutex.Lock()
	defer stream.activityMutex.Unlock()
	return stream.LastActivityAt
}

// StreamChunk represents a chunk of streamed data
type StreamChunk struct {
	StreamID string             `json:"streamId"`
	ChunkID  int64              `json:"chunkId"`
	Columns  []model.ColumnInfo `json:"columns,omitempty"` // Only in first chunk
	Rows     [][]interface{}    `json:"rows"`
	Metadata StreamMetadata     `json:"metadata"`
	more     bool
	probe    []interface{}
}

// StreamMetadata contains metadata about the stream
type StreamMetadata struct {
	RowCount      int64     `json:"rowCount"`
	ChunkSize     int       `json:"chunkSize"`
	ExecutionTime time.Time `json:"executionTime"`
}

// SupportsStreaming resolves a source's registered driver capability without
// opening a connection. It applies the same access and active-source gates as
// query execution before returning the capability.
func (ss *streamingService) SupportsStreaming(ctx context.Context, caller *security.Caller, dataSourceID string) (bool, error) {
	dataSource, err := ss.datasourceRepo.GetByID(ctx, dataSourceID)
	if err != nil {
		return false, fmt.Errorf("failed to get data source: %w", err)
	}
	if !caller.CanRead(dataSource) {
		return false, security.ErrDataSourceAccessDenied
	}
	if err := requireActiveDataSource(dataSource); err != nil {
		return false, err
	}
	driver, err := database.GetDriverRegistry().GetDriver(dataSource.Type)
	if err != nil {
		return false, fmt.Errorf("failed to resolve data source driver: %w", err)
	}
	return driver.GetCapabilities().SupportsStreaming, nil
}

// NewStreamingService creates a new streaming service.
func NewStreamingService(datasourceRepo repository.DataSourceRepository, connPool *database.ConnectionPool, translators ...*sql_translator.SQLTranslationManager) StreamingService {
	return NewStreamingServiceWithTableAuthorizer(datasourceRepo, connPool, nil, translators...)
}

// NewStreamingServiceWithTableAuthorizer creates a streaming service with
// optional per-table authorization. Existing callers retain the legacy constructor.
func NewStreamingServiceWithTableAuthorizer(datasourceRepo repository.DataSourceRepository, connPool *database.ConnectionPool, authorizer *security.TableAuthorizer, translators ...*sql_translator.SQLTranslationManager) StreamingService {
	return NewStreamingServiceWithTableAuthorizerAndStats(datasourceRepo, connPool, authorizer, nil, translators...)
}

// NewStreamingServiceWithTableAuthorizerAndStats creates a streaming service
// that contributes to the supplied gateway-wide statistics tracker.
func NewStreamingServiceWithTableAuthorizerAndStats(datasourceRepo repository.DataSourceRepository, connPool *database.ConnectionPool, authorizer *security.TableAuthorizer, stats *QueryStatsTracker, translators ...*sql_translator.SQLTranslationManager) StreamingService {
	return NewStreamingServiceWithTableAuthorizerAndStatsAndLimits(datasourceRepo, connPool, authorizer, stats, defaultMaxConcurrentQueriesPerTenant, translators...)
}

// NewStreamingServiceWithTableAuthorizerAndStatsAndLimits also configures the
// maximum number of streams one validated tenant may start or keep active.
func NewStreamingServiceWithTableAuthorizerAndStatsAndLimits(datasourceRepo repository.DataSourceRepository, connPool *database.ConnectionPool, authorizer *security.TableAuthorizer, stats *QueryStatsTracker, maxStreamsPerTenant int, translators ...*sql_translator.SQLTranslationManager) StreamingService {
	limiter := NewQueryAdmissionLimiter(defaultMaxConcurrentQueries, maxStreamsPerTenant)
	return NewStreamingServiceWithTableAuthorizerAndStatsAndAdmissionLimiter(datasourceRepo, connPool, authorizer, stats, limiter, translators...)
}

// NewStreamingServiceWithTableAuthorizerAndStatsAndAdmissionLimiter builds a
// streaming service using a shared process-level query admission limiter.
func NewStreamingServiceWithTableAuthorizerAndStatsAndAdmissionLimiter(datasourceRepo repository.DataSourceRepository, connPool *database.ConnectionPool, authorizer *security.TableAuthorizer, stats *QueryStatsTracker, limiter *QueryAdmissionLimiter, translators ...*sql_translator.SQLTranslationManager) StreamingService {
	return newStreamingService(datasourceRepo, connPool, authorizer, stats, limiter, defaultQuerySessionTTL, DefaultQueryBudgetLimits(), translators...)
}

func newStreamingService(datasourceRepo repository.DataSourceRepository, connPool *database.ConnectionPool, authorizer *security.TableAuthorizer, stats *QueryStatsTracker, limiter *QueryAdmissionLimiter, sessionTTL time.Duration, budgets QueryBudgetLimits, translators ...*sql_translator.SQLTranslationManager) StreamingService {
	translator := sql_translator.NewSQLTranslationManager(true)
	if len(translators) > 0 && translators[0] != nil {
		translator = translators[0]
	}
	validator := security.NewSQLValidator(10000)
	if translator.SupportsASTAnalysis() {
		validator.SetASTAnalyzer(translator)
	}
	if stats == nil {
		stats = NewQueryStatsTracker()
	}
	if limiter == nil {
		limiter = NewQueryAdmissionLimiter(defaultMaxConcurrentQueries, defaultMaxConcurrentQueriesPerTenant)
	}
	budgets = budgets.normalized()
	ss := &streamingService{
		datasourceRepo:          datasourceRepo,
		connPool:                connPool,
		activeStreams:           make(map[string]*ActiveStream),
		admissionLimiter:        limiter,
		streamTimeout:           budgets.MaxDuration,
		budgetLimits:            budgets,
		streamingSessionManager: newStreamingSessionManager(sessionTTL),
		sqlValidator:            validator,
		sqlTranslator:           translator,
		tableAuthorizer:         authorizer,
		stats:                   stats,
	}
	return ss
}

// ExecuteStreamQuery executes a query and returns a stream ID
func (ss *streamingService) ExecuteStreamQuery(ctx context.Context, caller *security.Caller, req *model.QueryRequest) (string, int64, error) {
	return ss.executeStreamQuery(ctx, caller, req, time.Time{}, model.QueryCountExact, nil)
}

func (ss *streamingService) executeStreamQuery(ctx context.Context, caller *security.Caller, req *model.QueryRequest, budgetDeadline time.Time, countMode model.QueryCountMode, responseCheck **security.AccessCheck) (string, int64, error) {
	requestCtx, requestCancel := withQueryTimeout(ctx, req.Timeout)
	defer requestCancel()

	// Bind parameters are validated before any data source is touched and
	// flow to both the stream statement and its count (#21).
	parameters, err := normalizeFetchParameters(req.Parameters)
	if err != nil {
		return "", 0, err
	}
	requestCtx = ss.tableAuthorizer.PinRequest(requestCtx)

	dataSource, err := ss.datasourceRepo.GetByID(requestCtx, req.DataSourceID)
	if err != nil {
		return "", 0, fmt.Errorf("failed to get data source: %w", err)
	}
	if !caller.CanRead(dataSource) {
		return "", 0, security.ErrDataSourceAccessDenied
	}

	// Inactive or errored sources must not open streams (#118)
	if err := requireActiveDataSource(dataSource); err != nil {
		return "", 0, err
	}

	requestCtx, check, err := ss.tableAuthorizer.BindAccess(requestCtx, caller, dataSource)
	if err != nil {
		return "", 0, err
	}
	if check != nil {
		// Only the bounded, principal-bound path can revalidate before release.
		if responseCheck == nil {
			return "", 0, security.ErrTableAccessDenied
		}
		*responseCheck = check
	}
	querySQL, err := ss.translateSQLIfNeeded(requestCtx, req.SQL, req.SourceDialect, string(dataSource.Type))
	if err != nil {
		return "", 0, fmt.Errorf("failed to translate SQL: %w", err)
	}
	var tables []sqlanalysis.TableReference
	if ss.tableAuthorizer != nil && ss.tableAuthorizer.Enabled() {
		if !ss.sqlValidator.SupportsASTAnalysis() {
			return "", 0, security.ErrTableAuthorizationUnavailable
		}
		analysis, err := ss.sqlValidator.AnalyzeStatementForDataSourceContext(requestCtx, querySQL, dataSource.Type)
		if err != nil {
			return "", 0, fmt.Errorf("SQL validation failed: %w", err)
		}
		auditlog.AddTableReferences(requestCtx, analysis.Tables)
		querySQL, parameters, err = ss.tableAuthorizer.PlanRead(requestCtx, caller, dataSource, analysis, querySQL, parameters)
		if err != nil {
			return "", 0, err
		}
		tables = analysis.Tables
	} else if ss.sqlValidator != nil {
		if err := ss.sqlValidator.ValidateStatementForDataSourceContext(requestCtx, querySQL, dataSource.Type); err != nil {
			return "", 0, fmt.Errorf("SQL validation failed: %w", err)
		}
	}

	if countMode == model.QueryCountNone && !noCountSQLSource(dataSource.Type) {
		return "", 0, ErrNoCountUnsupported
	}

	// Reserve capacity atomically before opening a source connection. The
	// reservation is held through query startup and transferred to ActiveStream
	// once the result cursor is registered.
	releaseAdmission, admitted := ss.acquireStreamAdmission(caller)
	if !admitted {
		return "", 0, ErrMaxConcurrentStreams
	}
	admissionTransferred := false
	defer func() {
		if !admissionTransferred {
			releaseAdmission()
		}
	}()
	if !ss.admissionLimiter.AllowQueryRequest(caller) {
		return "", 0, ErrQueryRateLimitExceeded
	}

	streamLifetime := ss.streamTimeout
	if streamLifetime <= 0 {
		streamLifetime = 5 * time.Minute
	}
	// Keep the result cursor alive after the first response while still
	// honoring cancellation and deadlines during query initialization.
	streamDeadline := time.Now().Add(streamLifetime)
	if !budgetDeadline.IsZero() && budgetDeadline.Before(streamDeadline) {
		streamDeadline = budgetDeadline
	}
	streamCtx, cancel := context.WithDeadline(context.WithoutCancel(requestCtx), streamDeadline)
	watchStop := make(chan struct{})
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-requestCtx.Done():
			cancel()
		case <-watchStop:
		}
	}()
	watcherStopped := false
	stopRequestWatcher := func() {
		if !watcherStopped {
			close(watchStop)
			<-watchDone
			watcherStopped = true
		}
	}
	streamTransferred := false
	defer func() {
		stopRequestWatcher()
		if !streamTransferred {
			cancel()
		}
	}()

	db, err := ss.connPool.GetConnection(streamCtx, dataSource)
	if err != nil {
		if requestCtx.Err() != nil {
			return "", 0, requestCtx.Err()
		}
		return "", 0, fmt.Errorf("failed to get connection: %w", err)
	}

	rows, err := db.QueryContext(streamCtx, querySQL, parameters...)
	if err != nil {
		if requestCtx.Err() != nil {
			return "", 0, requestCtx.Err()
		}
		return "", 0, fmt.Errorf("query execution failed: %w", err)
	}

	columns, err := rows.ColumnTypes()
	if err != nil {
		_ = rows.Close()
		if requestCtx.Err() != nil {
			return "", 0, requestCtx.Err()
		}
		return "", 0, fmt.Errorf("failed to get columns: %w", err)
	}
	columnInfo := ss.buildColumnInfo(columns, dataSource.Type)

	streamID := ss.generateStreamID()
	stream := &ActiveStream{
		ID:               streamID,
		DataSourceID:     req.DataSourceID,
		DatabaseType:     dataSource.Type,
		Rows:             rows,
		querySQL:         querySQL,
		rowGuard:         ss.tableAuthorizer.RowGuard(requestCtx, dataSource, caller),
		accessRequestID:  check.RequestID(),
		Columns:          columnInfo,
		Tables:           append([]sqlanalysis.TableReference(nil), tables...),
		StartedAt:        time.Now(),
		Deadline:         streamDeadline,
		LastActivityAt:   time.Now(),
		CancelFunc:       cancel,
		releaseAdmission: releaseAdmission,
	}
	ss.streamsMutex.Lock()
	ss.activeStreams[streamID] = stream
	ss.streamsMutex.Unlock()
	admissionTransferred = true

	var totalCount int64
	if countMode != model.QueryCountNone {
		totalCount, err = ss.getRowCount(requestCtx, db, querySQL, parameters...)
		if err != nil {
			_ = ss.CloseStream(streamID)
			if requestCtx.Err() != nil {
				return "", 0, requestCtx.Err()
			}
			return "", 0, fmt.Errorf("failed to get row count: %w", err)
		}
	}
	if err := requestCtx.Err(); err != nil {
		_ = ss.CloseStream(streamID)
		return "", 0, err
	}
	stopRequestWatcher()
	if err := requestCtx.Err(); err != nil {
		_ = ss.CloseStream(streamID)
		return "", 0, err
	}

	streamTransferred = true
	return streamID, totalCount, nil
}

func (ss *streamingService) acquireStreamAdmission(caller *security.Caller) (func(), bool) {
	ss.admissionInit.Do(func() {
		if ss.admissionLimiter == nil {
			ss.admissionLimiter = NewQueryAdmissionLimiter(defaultMaxConcurrentQueries, defaultMaxConcurrentQueriesPerTenant)
		}
	})
	return ss.admissionLimiter.Acquire(caller)
}

func (ss *streamingService) allowQueryRequest(caller *security.Caller) bool {
	ss.admissionInit.Do(func() {
		if ss.admissionLimiter == nil {
			ss.admissionLimiter = NewQueryAdmissionLimiter(defaultMaxConcurrentQueries, defaultMaxConcurrentQueriesPerTenant)
		}
	})
	return ss.admissionLimiter.AllowQueryRequest(caller)
}

// FetchStreamChunk fetches the next chunk of data from a stream
func (ss *streamingService) FetchStreamChunk(ctx context.Context, streamID string, batchSize int) (*StreamChunk, error) {
	return ss.fetchStreamChunk(ctx, streamID, batchSize, false)
}

// scanPointerPool recycles the transient column-scan buffer that fetchStreamChunk
// fills with &row[i] pointers before each Scan (sweep E4). Every element is
// cleared before returning the buffer to the pool, so it does not keep the
// previously scanned row alive.
var scanPointerPool = sync.Pool{
	New: func() any { return make([]interface{}, 0, 32) },
}

// fetchStreamChunk retains one lookahead row only for no-count sessions.
func (ss *streamingService) fetchStreamChunk(ctx context.Context, streamID string, batchSize int, lookahead bool) (*StreamChunk, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		_ = ss.CloseStream(streamID)
		return nil, err
	}

	ss.streamsMutex.RLock()
	stream, exists := ss.activeStreams[streamID]
	ss.streamsMutex.RUnlock()
	if !exists {
		return nil, fmt.Errorf("stream not found: %s", streamID)
	}

	stream.mutex.Lock()
	defer stream.mutex.Unlock()

	timeout := ss.streamTimeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	if !stream.Deadline.IsZero() && !time.Now().Before(stream.Deadline) {
		_ = ss.closeStreamLocked(streamID, stream)
		return nil, ErrQueryDurationLimitExceeded
	}
	if time.Since(stream.lastActivity()) > timeout {
		_ = ss.closeStreamLocked(streamID, stream)
		return nil, fmt.Errorf("stream timed out")
	}
	stream.touch(time.Now())

	if stream.CancelFunc != nil {
		// Sweep E3: the former per-fetch watchdog goroutine (a goroutine per
		// call, alive for the whole fetch even when the ctx was never cancelled)
		// is replaced by a context.AfterFunc callback. AfterFunc spawns no
		// goroutine until ctx is actually done, and stop() prevents a
		// not-yet-started callback when the fetch winds down normally. A stop()
		// returning false means the callback is already running (the ctx was
		// cancelled concurrently); not joining is safe because the callback is
		// exactly stream.CancelFunc — an idempotent cancel that touches no
		// stream state, only the streamCtx it owns.
		stop := context.AfterFunc(ctx, stream.CancelFunc)
		defer stop()
	}

	if err := ctx.Err(); err != nil {
		_ = ss.closeStreamLocked(streamID, stream)
		return nil, err
	}
	// One pooled scan buffer serves the whole batch (and the lookahead row):
	// it is refilled with &row[i] before every Scan, so only the row
	// destination itself needs a fresh allocation per row (sweep E4).
	n := len(stream.Columns)
	scanBuf := scanPointerPool.Get().([]interface{})
	if cap(scanBuf) < n {
		scanBuf = make([]interface{}, n)
	}
	scanBuf = scanBuf[:n]
	defer func() {
		// A pooled interface can otherwise retain the last scanned row and its
		// values after the caller has finished with the result.
		clear(scanBuf[:cap(scanBuf)])
		scanPointerPool.Put(scanBuf[:0])
	}()

	var rows [][]interface{}
	if lookahead && stream.pending != nil {
		rows = append(rows, stream.pending)
		stream.pending = nil
	}
	for len(rows) < batchSize {
		if err := ctx.Err(); err != nil {
			_ = ss.closeStreamLocked(streamID, stream)
			return nil, err
		}
		if !stream.Rows.Next() {
			if err := ctx.Err(); err != nil {
				_ = ss.closeStreamLocked(streamID, stream)
				return nil, err
			}
			break
		}

		row := make([]interface{}, n)
		for i := range scanBuf {
			scanBuf[i] = &row[i]
		}
		if err := stream.Rows.Scan(scanBuf...); err != nil {
			_ = ss.closeStreamLocked(streamID, stream)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, fmt.Errorf("error scanning row: %w", err)
		}
		rows = append(rows, row)
	}

	more := false
	if lookahead && len(rows) == batchSize {
		if err := ctx.Err(); err != nil {
			_ = ss.closeStreamLocked(streamID, stream)
			return nil, err
		}
		if stream.Rows.Next() {
			pending := make([]interface{}, n)
			for i := range scanBuf {
				scanBuf[i] = &pending[i]
			}
			if err := stream.Rows.Scan(scanBuf...); err != nil {
				_ = ss.closeStreamLocked(streamID, stream)
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				return nil, fmt.Errorf("error scanning lookahead row: %w", err)
			}
			stream.pending, more = pending, true
		}
	}
	if err := stream.Rows.Err(); err != nil {
		_ = ss.closeStreamLocked(streamID, stream)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("row iteration error: %w", err)
	}
	if err := ctx.Err(); err != nil {
		_ = ss.closeStreamLocked(streamID, stream)
		return nil, err
	}

	stream.RowsSent += int64(len(rows))
	stream.touch(time.Now())
	return &StreamChunk{
		StreamID: streamID,
		ChunkID:  stream.RowsSent,
		Columns:  stream.Columns,
		Rows:     rows,
		more:     more,
		probe:    stream.pending,
		Metadata: StreamMetadata{
			RowCount:      stream.RowsSent,
			ChunkSize:     batchSize,
			ExecutionTime: stream.StartedAt,
		},
	}, nil
}

// CloseStream closes an active stream. It cancels the query before waiting for
// an in-flight chunk read, then serializes row closure with that read.
func (ss *streamingService) CloseStream(streamID string) error {
	ss.streamsMutex.RLock()
	stream := ss.activeStreams[streamID]
	ss.streamsMutex.RUnlock()
	if stream == nil {
		// Closing is idempotent so concurrent expiry, timeout, and client-close
		// paths can safely converge on the same stream.
		return nil
	}

	if stream.CancelFunc != nil {
		stream.CancelFunc()
	}
	stream.mutex.Lock()
	defer stream.mutex.Unlock()
	return ss.closeStreamLocked(streamID, stream)
}

// CloseDataSourceStreams cancels active cursors associated with a data source.
// Admission slots and continuation sessions are released through CloseStream.
func (ss *streamingService) CloseDataSourceStreams(dataSourceID string) int {
	ss.streamsMutex.RLock()
	streamIDs := make([]string, 0)
	for streamID, stream := range ss.activeStreams {
		if stream.DataSourceID == dataSourceID {
			streamIDs = append(streamIDs, streamID)
		}
	}
	ss.streamsMutex.RUnlock()

	closed := 0
	for _, streamID := range streamIDs {
		if err := ss.CloseStream(streamID); err != nil {
			log.Printf("failed to close stream %s after data source %s invalidation: %v", streamID, dataSourceID, err)
			continue
		}
		closed++
	}
	return closed
}

func (ss *streamingService) closeSessionStream(session *StreamingSession) error {
	if session == nil {
		return nil
	}
	if err := ss.CloseStream(session.StreamID); err != nil {
		log.Printf("stream session cleanup failed for session %s (stream %s): %v", session.QueryID, session.StreamID, err)
		return err
	}
	if ss.streamingSessionManager != nil {
		ss.streamingSessionManager.Delete(session.QueryID)
	}
	return nil
}

// Invalidate the continuation even when closing its rows fails. Maintenance
// can retry closure through activeStreams without accepting the old token.
func (ss *streamingService) invalidateSessionStream(session *StreamingSession) {
	ss.streamingSessionManager.deleteIfCurrent(session)
	_ = ss.closeSessionStream(session)
}

// closeStreamLocked requires stream.mutex and keeps the session addressable
// until the underlying SQL rows have been closed successfully.
func (ss *streamingService) closeStreamLocked(streamID string, stream *ActiveStream) error {
	ss.streamsMutex.RLock()
	current := ss.activeStreams[streamID]
	ss.streamsMutex.RUnlock()
	if current != stream {
		return nil
	}

	if stream.CancelFunc != nil {
		stream.CancelFunc()
	}
	if stream.Rows != nil {
		// A cancelled stream reports the cancellation from Rows.Close; that
		// is the expected outcome of client cancellation, so the stream is
		// still deregistered instead of leaking and logging an error (#262).
		if err := stream.Rows.Close(); err != nil && !errors.Is(err, context.Canceled) {
			return fmt.Errorf("close stream %s rows: %w", streamID, err)
		}
	}

	deleted := false
	ss.streamsMutex.Lock()
	if ss.activeStreams[streamID] == stream {
		delete(ss.activeStreams, streamID)
		deleted = true
	}
	ss.streamsMutex.Unlock()
	if !deleted {
		return nil
	}
	if stream.releaseAdmission != nil {
		stream.releaseAdmission()
	}

	if ss.streamingSessionManager != nil {
		ss.streamingSessionManager.DeleteByStreamID(streamID)
	}
	return nil
}

// GetStreamStatus returns the status of an active stream.
func (ss *streamingService) GetStreamStatus(streamID string) (*ActiveStream, error) {
	ss.streamsMutex.RLock()
	stream := ss.activeStreams[streamID]
	ss.streamsMutex.RUnlock()
	if stream == nil {
		return nil, fmt.Errorf("stream not found: %s", streamID)
	}

	stream.mutex.Lock()
	defer stream.mutex.Unlock()
	ss.streamsMutex.RLock()
	current := ss.activeStreams[streamID]
	ss.streamsMutex.RUnlock()
	if current != stream {
		return nil, fmt.Errorf("stream not found: %s", streamID)
	}

	// Return a copy to avoid exposing mutable stream state.
	return &ActiveStream{
		ID:             stream.ID,
		DataSourceID:   stream.DataSourceID,
		DatabaseType:   stream.DatabaseType,
		Columns:        stream.Columns,
		StartedAt:      stream.StartedAt,
		LastActivityAt: stream.LastActivityAt,
		RowsSent:       stream.RowsSent,
		BytesSent:      stream.BytesSent,
	}, nil
}

// GetAllStreams returns all active streams
func (ss *streamingService) GetAllStreams() []*ActiveStream {
	ss.streamsMutex.RLock()
	defer ss.streamsMutex.RUnlock()

	streams := make([]*ActiveStream, 0, len(ss.activeStreams))
	for _, stream := range ss.activeStreams {
		streams = append(streams, stream)
	}

	return streams
}

// CleanupInactiveStreams closes streams that have exceeded their idle timeout.
func (ss *streamingService) CleanupInactiveStreams() int {
	timeout := ss.streamTimeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	cutoff := time.Now().Add(-timeout)

	ss.streamsMutex.RLock()
	streams := make(map[string]*ActiveStream, len(ss.activeStreams))
	for id, stream := range ss.activeStreams {
		streams[id] = stream
	}
	ss.streamsMutex.RUnlock()

	cleaned := 0
	for id, stream := range streams {
		stream.activityMutex.Lock()
		expired := stream.LastActivityAt.Before(cutoff) || (!stream.Deadline.IsZero() && !time.Now().Before(stream.Deadline))
		if expired && stream.CancelFunc != nil {
			stream.CancelFunc()
		}
		stream.activityMutex.Unlock()
		if !expired {
			continue
		}

		stream.mutex.Lock()
		if !stream.lastActivity().Before(cutoff) && (stream.Deadline.IsZero() || time.Now().Before(stream.Deadline)) {
			stream.mutex.Unlock()
			continue
		}
		err := ss.closeStreamLocked(id, stream)
		stream.mutex.Unlock()
		if err != nil {
			log.Printf("stream cleanup failed for inactive stream %s: %v", id, err)
			continue
		}
		cleaned++
	}
	return cleaned
}

// CleanupExpiredSessions closes each expired stream before removing its session.
// The per-session lock prevents cleanup from racing with continuation requests.
func (ss *streamingService) CleanupExpiredSessions(ctx context.Context) int {
	if ss.streamingSessionManager == nil {
		return 0
	}
	if ctx == nil {
		ctx = context.Background()
	}

	candidates := ss.streamingSessionManager.expiredSessions(time.Now())
	cleaned := 0
	for _, session := range candidates {
		if session.StreamID != "" {
			// Cancel first so a fetch blocked in Rows.Next can release the
			// continuation and stream locks before cleanup waits for them.
			ss.cancelStream(session.StreamID)
		}

		lockCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := session.continuationLock.Lock(lockCtx)
		cancel()
		if err != nil {
			log.Printf("stream session cleanup failed for expired session %s: waiting for continuation: %v", session.QueryID, err)
			continue
		}

		if !ss.streamingSessionManager.isCurrent(session) || !time.Now().After(session.ExpiresAt) {
			session.continuationLock.Unlock()
			continue
		}
		if session.StreamID != "" {
			if err := ss.CloseStream(session.StreamID); err != nil {
				log.Printf("stream session cleanup failed for expired session %s (stream %s): %v", session.QueryID, session.StreamID, err)
				session.continuationLock.Unlock()
				continue
			}
		}
		if ss.streamingSessionManager.deleteIfCurrent(session) || session.StreamID != "" {
			cleaned++
		}
		session.continuationLock.Unlock()
	}
	return cleaned
}

func (ss *streamingService) cancelStream(streamID string) {
	ss.streamsMutex.RLock()
	stream := ss.activeStreams[streamID]
	ss.streamsMutex.RUnlock()
	if stream != nil && stream.CancelFunc != nil {
		stream.CancelFunc()
	}
}

// StartCleanupRoutine starts maintenance until its owning server context ends.
func (ss *streamingService) StartCleanupRoutine(ctx context.Context, interval time.Duration) {
	if ctx == nil {
		ctx = context.Background()
	}
	if interval <= 0 {
		interval = time.Minute
	}
	if manager := ss.streamingSessionManager; manager != nil && manager.ttl > 0 {
		interval = min(interval, manager.ttl)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			inactive := ss.CleanupInactiveStreams()
			expired := ss.CleanupExpiredSessions(ctx)
			if inactive > 0 || expired > 0 {
				log.Printf("stream maintenance closed %d inactive streams and expired %d sessions", inactive, expired)
			}
		}
	}
}

// LiveSessionCount counts sessions that can still serve a continuation.
func (ss *streamingService) LiveSessionCount(now time.Time) int {
	manager := ss.streamingSessionManager
	manager.mutex.RLock()
	defer manager.mutex.RUnlock()
	count := 0
	for _, session := range manager.sessions {
		if now.Before(session.ExpiresAt) {
			count++
		}
	}
	return count
}

// HasLiveQuerySession reports whether this process still owns a continuation
// session for the query. It does not expose any session identifiers externally.
func (ss *streamingService) HasLiveQuerySession(queryID string) bool {
	if ss.streamingSessionManager == nil {
		return false
	}
	_, err := ss.streamingSessionManager.Get(queryID)
	return err == nil
}

// QuerySessionExpiry returns the actual expiry for a live local continuation.
func (ss *streamingService) QuerySessionExpiry(queryID string) (time.Time, bool) {
	if ss.streamingSessionManager == nil {
		return time.Time{}, false
	}
	ss.streamingSessionManager.mutex.RLock()
	defer ss.streamingSessionManager.mutex.RUnlock()
	session, exists := ss.streamingSessionManager.sessions[queryID]
	if !exists {
		return time.Time{}, false
	}
	return session.ExpiresAt, true
}

// EndTransportSession closes every query created by one remote MCP session.
func (ss *streamingService) EndTransportSession(sessionID string) {
	if sessionID == "" {
		return
	}
	manager := ss.streamingSessionManager
	manager.mutex.RLock()
	streamIDs := make([]string, 0)
	orphaned := make([]string, 0)
	for _, session := range manager.sessions {
		if session.creator.transportSessionID != sessionID {
			continue
		}
		if session.StreamID != "" {
			streamIDs = append(streamIDs, session.StreamID)
		} else {
			orphaned = append(orphaned, session.QueryID)
		}
	}
	manager.mutex.RUnlock()
	for _, streamID := range streamIDs {
		if err := ss.CloseStream(streamID); err != nil {
			log.Printf("MCP session stream cleanup failed: %v", err)
		}
	}
	for _, queryID := range orphaned {
		manager.Delete(queryID)
	}
}

// Shutdown closes all active streams after maintenance has stopped.
func (ss *streamingService) Shutdown() error {
	ss.streamsMutex.RLock()
	ids := make([]string, 0, len(ss.activeStreams))
	for id := range ss.activeStreams {
		ids = append(ids, id)
	}
	ss.streamsMutex.RUnlock()

	var closeErrors []error
	for _, id := range ids {
		if err := ss.CloseStream(id); err != nil {
			log.Printf("stream shutdown cleanup failed for stream %s: %v", id, err)
			closeErrors = append(closeErrors, err)
			// database/sql marks Rows closed even when its driver returns an
			// error. Retire our bookkeeping and release admission on retry.
			if retryErr := ss.CloseStream(id); retryErr != nil {
				closeErrors = append(closeErrors, retryErr)
			}
		}
	}
	if manager := ss.streamingSessionManager; manager != nil {
		manager.mutex.Lock()
		clear(manager.sessions)
		manager.mutex.Unlock()
	}
	return errors.Join(closeErrors...)
}

// Helper methods

func (ss *streamingService) generateStreamID() string {
	return fmt.Sprintf("stream_%d", time.Now().UnixNano())
}

func (ss *streamingService) getActiveStreamCount() int {
	ss.streamsMutex.RLock()
	defer ss.streamsMutex.RUnlock()
	return len(ss.activeStreams)
}

func (ss *streamingService) buildColumnInfo(columns []*sql.ColumnType, dbType model.DatabaseType) []model.ColumnInfo {
	columnInfo := make([]model.ColumnInfo, len(columns))

	for i, col := range columns {
		nullable, _ := col.Nullable()
		columnInfo[i] = model.ColumnInfo{
			Name:     col.Name(),
			Type:     ss.mapDatabaseTypeToStandard(col.DatabaseTypeName(), dbType, nullable),
			Nullable: nullable,
		}
	}

	return columnInfo
}

func (ss *streamingService) writeCSVHeader(writer io.Writer, columns []model.ColumnInfo) error {
	header := ""
	for i, col := range columns {
		if i > 0 {
			header += ","
		}
		header += col.Name
	}
	header += "\n"
	_, err := io.WriteString(writer, header)
	return err
}

func (ss *streamingService) writeCSVRows(writer io.Writer, rows [][]interface{}) error {
	for _, row := range rows {
		line := ""
		for i, val := range row {
			if i > 0 {
				line += ","
			}
			if val == nil {
				line += "NULL"
			} else {
				line += fmt.Sprintf("%v", val)
			}
		}
		line += "\n"
		if _, err := io.WriteString(writer, line); err != nil {
			return err
		}
	}
	return nil
}

// fetchWithStreaming executes a fetch query using the streaming approach
func (ss *streamingService) FetchWithStreaming(ctx context.Context, caller *security.Caller, req *model.FetchQueryRequest) (response *model.FetchQueryResponse, err error) {
	started := time.Now()
	dataSourceID := ""
	if req != nil {
		dataSourceID = req.DataSourceID
	}
	var databaseType model.DatabaseType
	defer func() {
		ss.stats.Record(dataSourceID, databaseType, err == nil, time.Since(started))
	}()
	if req == nil {
		return nil, fmt.Errorf("query request is required")
	}
	if err := req.CountMode.Validate(); err != nil {
		return nil, err
	}
	budget := newQueryBudgetState(started, ss.budgetLimits)
	defer func() {
		if err != nil && budget.expired(time.Now()) && errors.Is(err, context.DeadlineExceeded) {
			err = ErrQueryDurationLimitExceeded
			ss.stats.RecordBudgetExceeded()
		}
	}()
	ctx, cancel := withQueryTimeout(ctx, req.Timeout)
	defer cancel()
	ctx, budgetCancel := budget.withDeadline(ctx)
	defer budgetCancel()
	if ss.datasourceRepo != nil {
		if dataSource, lookupErr := ss.datasourceRepo.GetByID(ctx, req.DataSourceID); lookupErr == nil {
			databaseType = dataSource.Type
		}
	}
	if budget.expired(time.Now()) {
		ss.stats.RecordBudgetExceeded()
		return nil, ErrQueryDurationLimitExceeded
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Bind parameters are validated up front and flow to the stream
	// statement and its count exactly as provided (#21).
	parameters, err := normalizeFetchParameters(req.Parameters)
	if err != nil {
		return nil, err
	}

	// Create a new streaming session
	createdAt := time.Now()
	queryID := ss.generateSessionID()
	expiresAt := replicarouting.QuerySessionExpiry(ctx, createdAt.Add(ss.streamingSessionManager.ttl))
	if budget.deadline.Before(expiresAt) {
		expiresAt = budget.deadline
	}
	slug, err := querySessionSlug(ctx, queryID, expiresAt, ss.generateSlug)
	if err != nil {
		return nil, err
	}
	session := &StreamingSession{
		QueryID:      queryID,
		Slug:         slug,
		Token:        ss.generateToken(),
		creator:      querySessionPrincipalFromContext(ctx, caller),
		DataSourceID: req.DataSourceID,
		SQL:          req.SQL,
		Type:         req.Type,
		BatchSize:    req.BatchSize,
		CountMode:    req.CountMode,
		CreatedAt:    createdAt,
		ExpiresAt:    expiresAt,
		budget:       budget,
	}

	// Execute streaming query to get the stream ID
	streamReq := &model.QueryRequest{
		DataSourceID:  req.DataSourceID,
		SQL:           req.SQL,
		SourceDialect: req.SourceDialect,
		Parameters:    parameters,
		Limit:         req.BatchSize,
		Offset:        0,
		Timeout:       req.Timeout,
	}
	var check *security.AccessCheck
	streamID, totalCount, err := ss.executeStreamQuery(ctx, caller, streamReq, budget.deadline, req.CountMode, &check)
	if err != nil {
		if budget.expired(time.Now()) {
			ss.stats.RecordBudgetExceeded()
			return nil, ErrQueryDurationLimitExceeded
		}
		return nil, fmt.Errorf("failed to start streaming query: %w", err)
	}
	ss.streamsMutex.RLock()
	if active, ok := ss.activeStreams[streamID]; ok {
		session.Tables = append([]sqlanalysis.TableReference(nil), active.Tables...)
		session.SQL = active.querySQL
		session.rowGuard = active.rowGuard
		session.accessRequestID = active.accessRequestID
	}
	ss.streamsMutex.RUnlock()

	if check != nil {
		defer func() {
			if response != nil && err == nil {
				if denied := check.Confirm(ctx); denied != nil {
					ss.streamingSessionManager.Delete(session.QueryID)
					ss.CloseStream(streamID)
					response, err = nil, denied
				}
			}
		}()
	}
	// Fetch the first batch of data
	chunk, err := ss.fetchStreamChunk(ctx, streamID, req.BatchSize, req.CountMode == model.QueryCountNone)
	if err != nil {
		// Try to close the stream even if there was an error
		ss.CloseStream(streamID)
		if budget.expired(time.Now()) {
			ss.stats.RecordBudgetExceeded()
			return nil, ErrQueryDurationLimitExceeded
		}
		return nil, fmt.Errorf("failed to fetch stream chunk: %w", err)
	}

	// Convert columns to the expected format first: the row encoder needs the
	// column types to tell binary bytes from text bytes (#123).
	columns := make([]model.ColumnInfo, len(chunk.Columns))
	for i, col := range chunk.Columns {
		columns[i] = model.ColumnInfo{
			Name:     col.Name,
			Type:     col.Type,
			Nullable: col.Nullable,
		}
	}

	// Convert chunk data to the expected format through the same wire
	// encoding the pagination path uses, so both modes return identical JSON.
	entries := make([]*[]interface{}, 0, len(chunk.Rows))
	for _, row := range chunk.Rows {
		encodeFetchRow(row, columns)
		entry := row
		entries = append(entries, &entry)
	}

	if budget.expired(time.Now()) {
		ss.CloseStream(streamID)
		ss.stats.RecordBudgetExceeded()
		return nil, ErrQueryDurationLimitExceeded
	}
	account := budget.accountPage
	if req.CountMode == model.QueryCountNone {
		account = func(columns []model.ColumnInfo, rows []*[]interface{}) error {
			return accountNoCountPage(&budget, columns, rows, encodedNoCountProbe(chunk.probe, columns))
		}
	}
	if err := account(columns, entries); err != nil {
		ss.CloseStream(streamID)
		if err == ErrQueryResultLimitExceeded {
			ss.stats.RecordBudgetExceeded()
		}
		return nil, err
	}
	if budget.expired(time.Now()) {
		ss.CloseStream(streamID)
		ss.stats.RecordBudgetExceeded()
		return nil, ErrQueryDurationLimitExceeded
	}
	session.budget = budget

	// Create a response similar to pagination service
	response = &model.FetchQueryResponse{
		QueryID:    session.QueryID,
		Slug:       session.Slug,
		Token:      session.Token,
		NextURI:    "", // We'll set this if there are more results
		Columns:    columns,
		Entries:    entries,
		TotalCount: int(totalCount),
	}

	more := len(entries) < int(totalCount)
	if req.CountMode == model.QueryCountNone {
		more = chunk.more
		response.CountMode, response.HasMore = model.QueryCountNone, &more
	}
	if more {
		// Add NextURI if there are more results
		response.NextURI = ss.buildNextURI(session.QueryID, session.Slug, session.Token, req.BatchSize)

		// Update session data
		session.StreamID = streamID
		session.Columns = columns
		session.Entries = entries
		session.TotalRows = totalCount
		session.FetchedRows = int64(len(entries))

		// Store the session
		ss.streamingSessionManager.Store(session)

	} else {
		ss.CloseStream(streamID)
	}

	return response, nil
}

// fetchNextBatchWithStreaming fetches the next batch using the streaming approach
func (ss *streamingService) FetchNextBatchWithStreaming(ctx context.Context, caller *security.Caller, queryID, slug, token string, batchSize int) (out *model.FetchQueryResponse, returnErr error) {
	ctx, cancel := withQueryTimeout(ctx, defaultQueryTimeoutSeconds)
	defer cancel()

	// Serialize continuation requests for a session. Reusing the same token
	// concurrently lets the first request advance the cursor; later requests
	// wait here and are rejected when they present the now-stale token.
	session, err := ss.streamingSessionManager.getAndLock(ctx, queryID)
	if err != nil {
		return nil, err
	}
	defer session.continuationLock.Unlock()

	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := session.validateToken(slug, token); err != nil {
		return nil, err
	}

	// Match the creator's user and tenant without exposing session existence.
	if session.creator != querySessionPrincipalFromContext(ctx, caller) {
		return nil, ErrQuerySessionUnavailable
	}
	session.budget.ensure(session.CreatedAt, ss.budgetLimits, session.FetchedRows)
	ctx, budgetCancel := session.budget.withDeadline(ctx)
	defer budgetCancel()
	if session.budget.expired(time.Now()) {
		ss.discardBudgetSession(session)
		return nil, ErrQueryDurationLimitExceeded
	}

	// Re-check the data source on continuation: the source may have been
	// disabled or deleted since the session was created (#118). A source that
	// can no longer serve queries also invalidates its engine cursor. The active
	// stream already holds this session's connection, so the re-check needs the
	// status and access snapshot, not decrypted credentials.
	security.RecordAccessBinding(ctx, session.accessRequestID, session.DataSourceID)
	datasource, err := ss.datasourceRepo.GetForRevalidation(ctx, session.DataSourceID)
	if err != nil {
		if session.budget.expired(time.Now()) {
			ss.discardBudgetSession(session)
			return nil, ErrQueryDurationLimitExceeded
		}
		if errors.Is(err, repository.ErrDataSourceNotFound) {
			ss.invalidateSessionStream(session)
		}
		return nil, fmt.Errorf("failed to get data source: %w", err)
	}
	if !caller.CanRead(datasource) {
		ss.invalidateSessionStream(session)
		return nil, security.ErrDataSourceAccessDenied
	}
	if err := requireActiveDataSource(datasource); err != nil {
		ss.invalidateSessionStream(session)
		return nil, err
	}
	ctx, check, err := ss.tableAuthorizer.BindAccess(ctx, caller, datasource)
	if err != nil {
		ss.invalidateSessionStream(session)
		return nil, err
	}
	if check != nil {
		defer func() {
			if out != nil && returnErr == nil {
				if denied := check.Confirm(ctx); denied != nil {
					ss.invalidateSessionStream(session)
					out, returnErr = nil, denied
				}
			}
		}()
	}
	if err := reauthorizeSavedQuery(ctx, caller, datasource, ss.tableAuthorizer, ss.sqlValidator, session.SQL, session.Tables, session.rowGuard); err != nil {
		if session.budget.expired(time.Now()) {
			ss.discardBudgetSession(session)
			return nil, ErrQueryDurationLimitExceeded
		}
		ss.invalidateSessionStream(session)
		return nil, err
	}
	if session.budget.expired(time.Now()) {
		ss.discardBudgetSession(session)
		return nil, ErrQueryDurationLimitExceeded
	}

	// Check if stream exists and is valid
	_, err = ss.GetStreamStatus(session.StreamID)
	if err != nil {
		_ = ss.closeSessionStream(session)
		return nil, ErrQuerySessionUnavailable
	}
	if !ss.allowQueryRequest(caller) {
		return nil, ErrQueryRateLimitExceeded
	}

	batchSize = effectiveContinuationBatchSize(batchSize, session.BatchSize)
	// Fetch the next chunk of data. A disconnected page request cancels the
	// engine query and releases its cursor.
	chunk, err := ss.fetchStreamChunk(ctx, session.StreamID, batchSize, session.CountMode == model.QueryCountNone)
	if err != nil {
		if session.budget.expired(time.Now()) {
			ss.discardBudgetSession(session)
			return nil, ErrQueryDurationLimitExceeded
		}
		_ = ss.closeSessionStream(session)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("failed to fetch stream chunk: %w", err)
	}
	if session.budget.expired(time.Now()) {
		ss.discardBudgetSession(session)
		return nil, ErrQueryDurationLimitExceeded
	}
	if ctx.Err() != nil {
		_ = ss.closeSessionStream(session)
		return nil, ctx.Err()
	}

	// Convert columns first: the row encoder needs the column types to tell
	// binary bytes from text bytes (#123).
	var columns []model.ColumnInfo
	if len(chunk.Columns) > 0 {
		// Use columns from the current chunk
		columns = make([]model.ColumnInfo, len(chunk.Columns))
		for i, col := range chunk.Columns {
			columns[i] = model.ColumnInfo{
				Name:     col.Name,
				Type:     col.Type,
				Nullable: col.Nullable,
			}
		}
	} else {
		// Use columns from the session
		columns = session.Columns
	}

	// Convert chunk data to the expected format through the same wire
	// encoding the pagination path uses, so continuation batches are
	// identical to first batches.
	entries := make([]*[]interface{}, 0, len(chunk.Rows))
	for _, row := range chunk.Rows {
		encodeFetchRow(row, columns)
		entry := row
		entries = append(entries, &entry)
	}

	account := session.budget.accountPage
	if session.CountMode == model.QueryCountNone {
		account = func(columns []model.ColumnInfo, rows []*[]interface{}) error {
			return accountNoCountPage(&session.budget, columns, rows, encodedNoCountProbe(chunk.probe, columns))
		}
	}
	if err := account(columns, entries); err != nil {
		if err == ErrQueryResultLimitExceeded {
			ss.discardBudgetSession(session)
		} else {
			ss.invalidateSessionStream(session)
		}
		return nil, err
	}
	if session.budget.expired(time.Now()) {
		ss.discardBudgetSession(session)
		return nil, ErrQueryDurationLimitExceeded
	}

	// Remember an explicit override only after the page succeeds.
	session.BatchSize = batchSize
	// Update session data
	session.Entries = entries
	session.FetchedRows += int64(len(entries))
	session.Token = ss.generateToken()

	// Create a response similar to pagination service
	response := &model.FetchQueryResponse{
		QueryID:    session.QueryID,
		Slug:       session.Slug,
		Token:      session.Token,
		Columns:    columns,
		Entries:    entries,
		TotalCount: int(session.TotalRows),
	}

	// Add NextURI if there are more results
	more := session.FetchedRows < session.TotalRows
	if session.CountMode == model.QueryCountNone {
		more = chunk.more
		response.CountMode, response.HasMore = model.QueryCountNone, &more
	}
	if more {
		response.NextURI = ss.buildNextURI(session.QueryID, session.Slug, session.Token, batchSize)
	} else {
		// Close the stream if no more results
		_ = ss.closeSessionStream(session)
	}

	return response, nil
}

// buildNextURI builds the next URI for fetching more data
func (ss *streamingService) buildNextURI(queryID, slug, token string, batchSize int) string {
	return fmt.Sprintf("/api/v1/fetch/%s/%s/%s?batch_size=%d", queryID, slug, token, batchSize)
}

// Helper functions

func (ss *streamingService) generateSessionID() string {
	return uuid.New().String()
}

func (ss *streamingService) generateSlug() string {
	return uuid.New().String()[:8]
}

func (ss *streamingService) generateToken() string {
	return newContinuationToken()
}

// getRowCount gets the total row count for the query
func (ss *streamingService) getRowCount(ctx context.Context, db *sql.DB, sql string, args ...interface{}) (int64, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	return countRowsInQuery(ctx, db, sql, args...)
}

// sharedTypeMapper is the same mapper the pagination path uses, so both
// execution paths report identical standardized column types for the same
// query (#260).
var sharedTypeMapper = utils.NewDataTypeMapper()

// mapDatabaseTypeToStandard maps a database column type to the standardized
// type. Families the shared DataTypeMapper covers go through it so pagination
// and streaming agree exactly; the remaining families keep the generic
// matcher below (#260).
func (ss *streamingService) mapDatabaseTypeToStandard(dbTypeName string, dbType model.DatabaseType, nullable bool) model.StandardizedType {
	if sharedTypeMapper.CoversStandardTypeMapping(dbType) {
		return sharedTypeMapper.MapToStandardType(dbType, dbTypeName, nullable)
	}
	return ss.mapGenericDatabaseTypeToStandard(dbTypeName, nullable)
}

// mapGenericDatabaseTypeToStandard provides generic type mapping
func (ss *streamingService) mapGenericDatabaseTypeToStandard(dbTypeName string, nullable bool) model.StandardizedType {
	upperTypeName := strings.ToUpper(dbTypeName)

	switch {
	case strings.Contains(upperTypeName, "BIGINT"):
		return model.StandardizedTypeBigInt
	case strings.Contains(upperTypeName, "INT"):
		return model.StandardizedTypeInteger
	case strings.Contains(upperTypeName, "FLOAT"), strings.Contains(upperTypeName, "REAL"):
		return model.StandardizedTypeFloat
	case strings.Contains(upperTypeName, "DOUBLE"):
		return model.StandardizedTypeDouble
	case strings.Contains(upperTypeName, "DECIMAL"), strings.Contains(upperTypeName, "NUMERIC"):
		return model.StandardizedTypeDecimal
	case strings.Contains(upperTypeName, "VARCHAR"), strings.Contains(upperTypeName, "CHAR"),
		strings.Contains(upperTypeName, "TEXT"), strings.Contains(upperTypeName, "CLOB"):
		return model.StandardizedTypeString
	case strings.Contains(upperTypeName, "DATETIME"):
		return model.StandardizedTypeDateTime
	case strings.Contains(upperTypeName, "DATE"):
		return model.StandardizedTypeDate
	case strings.Contains(upperTypeName, "TIMESTAMP"):
		return model.StandardizedTypeTimestamp
	case strings.Contains(upperTypeName, "TIME"):
		return model.StandardizedTypeTime
	case strings.Contains(upperTypeName, "BOOLEAN"), strings.Contains(upperTypeName, "BOOL"):
		return model.StandardizedTypeBoolean
	case strings.Contains(upperTypeName, "BINARY"), strings.Contains(upperTypeName, "VARBINARY"),
		strings.Contains(upperTypeName, "BLOB"), strings.Contains(upperTypeName, "IMAGE"):
		return model.StandardizedTypeBinary
	default:
		return model.StandardizedTypeString
	}
}
