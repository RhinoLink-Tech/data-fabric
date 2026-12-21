package service

import (
	"context"
	"sync"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/replicarouting"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/google/uuid"
)

const defaultQuerySessionTTL = 30 * time.Minute

// querySessionPrincipal keeps session ownership separate from the data-source
// grant, which may allow the same user to read across tenant claims.
type querySessionPrincipal struct {
	tenantID           string
	userID             string
	transportSessionID string
}

func querySessionPrincipalFor(caller *security.Caller) querySessionPrincipal {
	if caller == nil {
		return querySessionPrincipal{}
	}
	return querySessionPrincipal{tenantID: caller.TenantID, userID: caller.UserID}
}

func querySessionPrincipalFromContext(ctx context.Context, caller *security.Caller) querySessionPrincipal {
	principal := querySessionPrincipalFor(caller)
	principal.transportSessionID, _ = replicarouting.TransportSession(ctx)
	return principal
}

// newContinuationToken creates an opaque random UUIDv4. Continuation tokens
// are credentials: a successful fetch rotates the token, making earlier
// continuation links unusable.
func newContinuationToken() string {
	return uuid.New().String()
}

// sessionContinuationLock serializes state changes for one query session while
// allowing a waiting request to stop when its context is cancelled.
type sessionContinuationLock struct {
	once sync.Once
	gate chan struct{}
}

func (lock *sessionContinuationLock) Lock(ctx context.Context) error {
	lock.once.Do(func() {
		lock.gate = make(chan struct{}, 1)
	})
	if ctx == nil {
		ctx = context.Background()
	}

	select {
	case lock.gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// TryLock takes the continuation lock without waiting.
func (lock *sessionContinuationLock) TryLock() bool {
	lock.once.Do(func() { lock.gate = make(chan struct{}, 1) })
	select {
	case lock.gate <- struct{}{}:
		return true
	default:
		return false
	}
}

func (lock *sessionContinuationLock) Unlock() {
	lock.once.Do(func() {
		lock.gate = make(chan struct{}, 1)
	})
	// Release without ownership state: if no lock is actually held (a stray
	// second Unlock, or one after Lock returned an error), this is a safe
	// no-op instead of blocking on the empty gate forever (sweep E2).
	select {
	case <-lock.gate:
	default:
	}
}

func validateContinuationToken(sessionSlug, sessionToken, slug, token string) error {
	if sessionSlug != slug || sessionToken != token {
		return ErrInvalidQuerySession
	}
	return nil
}
