package security

import (
	"context"
	"sync/atomic"
)

type accessCaptureKey struct{}
type AccessEvidence struct{ RequestID, SourceID string }

// WithAccessCapture lets the transport audit the server-side request binding
// without copying bearer credentials, SQL or any filter values.
func WithAccessCapture(ctx context.Context) context.Context {
	return context.WithValue(ctx, accessCaptureKey{}, new(atomic.Pointer[AccessEvidence]))
}

// Keep the first binding. A continuation belongs to the grant under which
// the cursor opened, even if a replacement grant now exists.
func RecordAccessBinding(ctx context.Context, id, source string) {
	if ctx == nil || id == "" || source == "" {
		return
	}
	if holder, ok := ctx.Value(accessCaptureKey{}).(*atomic.Pointer[AccessEvidence]); ok {
		holder.CompareAndSwap(nil, &AccessEvidence{RequestID: id, SourceID: source})
	}
}
func AccessBinding(ctx context.Context) AccessEvidence {
	if ctx != nil {
		if holder, ok := ctx.Value(accessCaptureKey{}).(*atomic.Pointer[AccessEvidence]); ok {
			if e := holder.Load(); e != nil {
				return *e
			}
		}
	}
	return AccessEvidence{}
}

func (check *AccessCheck) RequestID() string {
	if check == nil {
		return ""
	}
	return check.lease.RequestID
}
