package controller

import (
	"net/http"

	"github.com/RhinoLink-Tech/data-fabric/internal/auditlog"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/RhinoLink-Tech/data-fabric/internal/security/approval"
	"github.com/gin-gonic/gin"
)

const accessObservationLimit = 100

// Keep tenant, request and source selection identical for review and export.
// No client-supplied identity or resource filter participates in either path.
func auditReader(c *gin.Context, policy *TablePolicyController) *security.Caller {
	actor := security.CallerFromGin(c)
	if actor == nil || actor.TenantID == "" || actor.UserID == "" || !security.CallerHasRole(actor.Roles, "access_auditor") || !policy.AccessEnabled() || c.Request.URL.RawQuery != "" {
		return nil
	}
	return actor
}

type accessReport struct {
	review    approval.ReviewHistory
	events    []auditlog.Event
	truncated bool
}

func (ac *AuditController) accessReport(c *gin.Context, policy *TablePolicyController, actor *security.Caller, filter auditlog.Filter) (accessReport, error) {
	ctx := c.Request.Context()
	receipt, err := policy.manager.AccessRequests().History(ctx, actor.TenantID, c.Param("id"))
	if err != nil {
		return accessReport{}, err
	}
	if ac == nil || ac.store == nil {
		return accessReport{}, approval.ErrUnavailable
	}
	filter.TenantID = actor.TenantID
	filter.AccessRequestID = receipt.RequestID
	filter.DataSourceID = receipt.SourceID
	filter.Limit = accessObservationLimit + 1
	page, err := ac.store.List(ctx, filter)
	if err != nil {
		return accessReport{}, approval.ErrUnavailable
	}
	for _, e := range page.Events {
		if e.TenantID != actor.TenantID || e.DataSourceID != receipt.SourceID || e.AccessRequestID != receipt.RequestID ||
			(filter.From != nil && e.OccurredAt.Before(*filter.From)) || (filter.To != nil && !e.OccurredAt.Before(*filter.To)) {
			return accessReport{}, approval.ErrUnavailable
		}
	}
	events := page.Events
	truncated := len(events) > accessObservationLimit
	if truncated {
		events = events[:accessObservationLimit]
	}
	return accessReport{review: receipt, events: events, truncated: truncated}, nil
}

// AccessHistory returns the authoritative review transitions and a bounded
// sample of observed transport outcomes. The latter can lag or be pruned.
func (ac *AuditController) AccessHistory(policy *TablePolicyController) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		actor := auditReader(c, policy)
		if actor == nil {
			writeAccessError(c, approval.ErrDenied)
			return
		}
		report, err := ac.accessReport(c, policy, actor, auditlog.Filter{})
		if err != nil {
			writeAccessError(c, err)
			return
		}
		observations := make([]gin.H, 0, len(report.events))
		for _, e := range report.events {
			observations = append(observations, gin.H{"actor": e.ActorID, "operation": e.Operation, "transport": e.Transport, "decision": e.Decision, "outcome": e.Outcome,
				"policyRevision": e.PolicyRevision, "at": e.OccurredAt, "eventId": e.ID})
		}
		c.JSON(http.StatusOK, gin.H{"review": report.review, "observations": observations, "truncated": report.truncated, "coverage": "observed_only"})
	}
}
