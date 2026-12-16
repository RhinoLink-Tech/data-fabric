package service

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSessionContinuationLockHonorsCancellation(t *testing.T) {
	var lock sessionContinuationLock
	if err := lock.Lock(context.Background()); err != nil {
		t.Fatalf("Lock() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := lock.Lock(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Lock(cancelled context) error = %v, want context.Canceled", err)
	}
	lock.Unlock()
}

// Sweep E2: Unlock carries no ownership state, so a release reached without a
// held lock (a stray second Unlock, or one after Lock returned an error)
// blocks on the empty gate forever and hangs its caller. The release must be
// a non-blocking no-op when nothing is held.
func TestSessionContinuationLockUnlockWithoutHeldLockDoesNotBlock(t *testing.T) {
	var lock sessionContinuationLock
	if err := lock.Lock(context.Background()); err != nil {
		t.Fatalf("Lock() error = %v", err)
	}
	lock.Unlock() // gate is now empty and no one holds the lock

	// A stray double-unlock must not wedge the calling goroutine.
	released := make(chan struct{})
	go func() {
		lock.Unlock()
		close(released)
	}()
	select {
	case <-released:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("Unlock blocked with no lock held; ownership-checked or non-blocking release required")
	}

	// Same for a Lock that was cancelled before acquiring: the caller may still
	// release defensively in cleanup, and that release must return promptly.
	// Re-acquire first so the gate is full: a pre-cancelled Lock against an
	// EMPTY gate is a select tie (both the buffered send and <-ctx.Done() are
	// ready) and may legitimately acquire — the lock only promises to abort a
	// request that is actually WAITING. With the gate contended the cancelled
	// ctx has only one ready case, deterministically context.Canceled.
	if err := lock.Lock(context.Background()); err != nil {
		t.Fatalf("re-acquire error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := lock.Lock(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Lock(cancelled context) error = %v, want context.Canceled", err)
	}
	releasedAfterCancelled := make(chan struct{})
	go func() {
		lock.Unlock()
		close(releasedAfterCancelled)
	}()
	select {
	case <-releasedAfterCancelled:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("Unlock blocked after Lock returned without acquiring; non-blocking release required")
	}
}
