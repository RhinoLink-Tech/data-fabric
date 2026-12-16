package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/repository"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

// revalidationRecorderRepository records which datasource lookup a continuation
// re-check goes through. GetByID decrypts credentials (needed only when opening
// a connection); GetForRevalidation is the decryption-free authorization
// snapshot that must be enough for re-checking a session whose cursor already
// holds its connection.
type revalidationRecorderRepository struct {
	repository.DataSourceRepository
	source            *model.DataSource
	lastLookup        string
	getByIDCalls      int
	revalidationCalls int
}

func (r *revalidationRecorderRepository) GetByID(_ context.Context, id string) (*model.DataSource, error) {
	r.getByIDCalls++
	r.lastLookup = "GetByID"
	return r.source, nil
}

func (r *revalidationRecorderRepository) GetForRevalidation(_ context.Context, id string) (*model.DataSource, error) {
	r.revalidationCalls++
	r.lastLookup = "GetForRevalidation"
	return r.source, nil
}

func revalidationSource(owner, tenant string) *model.DataSource {
	return &model.DataSource{
		ID: "ds-1", Type: model.DatabaseTypeMySQL, Status: model.DataSourceStatusActive,
		OwnerID: owner, TenantID: tenant,
	}
}

// The streaming continuation never reopens a connection: the active stream
// holds it. Its per-batch re-check must therefore use the decryption-free
// lookup instead of paying a vault decrypt of every stored secret.
func TestStreamingContinuationRecheckUsesDecryptionFreeLookup(t *testing.T) {
	source := revalidationSource("alice", "tenant-a")
	repo := &revalidationRecorderRepository{source: source}

	// A caller from another tenant reaches the datasource re-check (the lookup
	// itself) and is then denied by CanRead; the stream is never touched.
	foreign := &security.Caller{UserID: "eve", TenantID: "other"}

	streaming := NewStreamingService(repo, nil, newTestSQLTranslationManager()).(*streamingService)
	streaming.streamingSessionManager.Store(&StreamingSession{
		QueryID: "query-1", Slug: "slug-1", Token: "token-1", creator: querySessionPrincipalFor(foreign),
		DataSourceID: source.ID, SQL: "SELECT 1", CountMode: model.QueryCountExact,
		TotalRows: 10, ExpiresAt: time.Now().Add(time.Minute), StreamID: "stream-1",
	})
	streaming.activeStreams["stream-1"] = &ActiveStream{ID: "stream-1", DataSourceID: source.ID}

	_, err := streaming.FetchNextBatchWithStreaming(context.Background(), foreign, "query-1", "slug-1", "token-1", 5)
	if !errors.Is(err, security.ErrDataSourceAccessDenied) {
		t.Fatalf("FetchNextBatchWithStreaming() error = %v, want %v", err, security.ErrDataSourceAccessDenied)
	}
	if repo.lastLookup != "GetForRevalidation" {
		t.Errorf("streaming re-check went through %s, want the decryption-free GetForRevalidation", repo.lastLookup)
	}
	if repo.getByIDCalls != 0 {
		t.Errorf("streaming re-check called the decrypting GetByID %d times, want 0", repo.getByIDCalls)
	}
}

// A native API cursor never reopens a connection on continuation either, so the
// non-streaming re-check must also skip credential decryption for it.
func TestFetchNextBatchNativeAPIContinuationUsesDecryptionFreeLookup(t *testing.T) {
	source := revalidationSource("alice", "tenant-a")
	repo := &revalidationRecorderRepository{source: source}

	foreign := &security.Caller{UserID: "eve", TenantID: "other"}
	qs := NewQueryService(repo, nil, false, newTestSQLTranslationManager()).(*queryService)
	qs.sessionManager.Store(&QuerySession{
		QueryID: "q-1", Slug: "slug-1", Token: "token-1", creator: querySessionPrincipalFor(foreign),
		DataSourceID: source.ID, SQL: "SELECT 1", CountMode: model.QueryCountExact,
		Cursor: &nativeAPIQueryCursor{}, TotalRows: 10,
		ExpiresAt: time.Now().Add(time.Minute),
	})

	_, err := qs.FetchNextBatch(context.Background(), foreign, "q-1", "slug-1", "token-1", 5)
	if !errors.Is(err, security.ErrDataSourceAccessDenied) {
		t.Fatalf("FetchNextBatch() error = %v, want %v", err, security.ErrDataSourceAccessDenied)
	}
	if repo.lastLookup != "GetForRevalidation" {
		t.Errorf("native API re-check went through %s, want the decryption-free GetForRevalidation", repo.lastLookup)
	}
	if repo.getByIDCalls != 0 {
		t.Errorf("native API re-check called the decrypting GetByID %d times, want 0", repo.getByIDCalls)
	}
}

// The legacy offset cursor reopens a connection (and re-runs the query) on
// every continuation, so it must keep loading the full decrypting datasource.
// This pins the boundary so the slim lookup is never used where a fresh
// connection is about to be opened with it.
func TestFetchNextBatchLegacyContinuationKeepsDecryptingLookup(t *testing.T) {
	source := revalidationSource("alice", "tenant-a")
	repo := &revalidationRecorderRepository{source: source}

	foreign := &security.Caller{UserID: "eve", TenantID: "other"}
	qs := NewQueryService(repo, nil, false, newTestSQLTranslationManager()).(*queryService)
	qs.sessionManager.Store(&QuerySession{
		QueryID: "q-1", Slug: "slug-1", Token: "token-1", creator: querySessionPrincipalFor(foreign),
		DataSourceID: source.ID, SQL: "SELECT 1", CountMode: model.QueryCountExact,
		Cursor: nil, TotalRows: 10, ExpiresAt: time.Now().Add(time.Minute),
	})

	_, err := qs.FetchNextBatch(context.Background(), foreign, "q-1", "slug-1", "token-1", 5)
	if !errors.Is(err, security.ErrDataSourceAccessDenied) {
		t.Fatalf("FetchNextBatch() error = %v, want %v", err, security.ErrDataSourceAccessDenied)
	}
	if repo.lastLookup != "GetByID" {
		t.Errorf("legacy re-check went through %s, want GetByID (it will open a connection)", repo.lastLookup)
	}
	if repo.revalidationCalls != 0 {
		t.Errorf("legacy re-check used the slim lookup %d times, want 0 (credentials are needed)", repo.revalidationCalls)
	}
}
