package controller

import (
	"net/http"

	"github.com/RhinoLink-Tech/data-fabric/internal/auditlog"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/RhinoLink-Tech/data-fabric/internal/security/approval"
	"github.com/gin-gonic/gin"
)

// AccessHistory returns the authoritative review transitions and a bounded
// sample of observed, asynchronous transport outcomes. The latter can lag or
// be pruned. No tenant ID, actor or data source is taken from request filters.
func (ac *AuditController) AccessHistory(policy *TablePolicyController) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		actor := security.CallerFromGin(c)
		if actor == nil || actor.TenantID == "" || actor.UserID == "" || !security.CallerHasRole(actor.Roles, "access_auditor") || !policy.AccessEnabled() || c.Request.URL.RawQuery != "" {
			writeAccessError(c, approval.ErrDenied)
			return
		}
		ctx := c.Request.Context()
		receipt, err := policy.manager.AccessRequests().History(ctx, actor.TenantID, c.Param("id"))
		if err != nil {
			writeAccessError(c, err)
			return
		}
		if ac == nil || ac.store == nil {
			writeAccessError(c, approval.ErrUnavailable)
			return
		}
		filter := auditlog.Filter{AccessRequestID: receipt.RequestID, TenantID: actor.TenantID, DataSourceID: receipt.SourceID, Limit: 100}
		page, err := ac.store.List(ctx, filter)
		if err != nil {
			writeAccessError(c, approval.ErrUnavailable)
			return
		}
		observations := make([]gin.H, 0, len(page.Events))
		for _, e := range page.Events {
			if e.TenantID != actor.TenantID || e.DataSourceID != receipt.SourceID || e.AccessRequestID != receipt.RequestID {
				writeAccessError(c, approval.ErrUnavailable)
				return
			}
			observations = append(observations, gin.H{"actor": e.ActorID, "operation": e.Operation, "transport": e.Transport, "decision": e.Decision, "outcome": e.Outcome,
				"policyRevision": e.PolicyRevision, "at": e.OccurredAt, "eventId": e.ID})
		}
		c.JSON(http.StatusOK, gin.H{"review": receipt, "observations": observations, "truncated": page.Total > int64(len(observations)), "coverage": "observed_only"})
	}
}
