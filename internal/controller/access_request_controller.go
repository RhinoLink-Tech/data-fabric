package controller

import (
	"errors"
	"net/http"

	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/RhinoLink-Tech/data-fabric/internal/security/approval"
	"github.com/gin-gonic/gin"
)

type accessProposal struct {
	ExpectedGeneration int64    `json:"expected_generation"`
	Source             string   `json:"source_id"`
	Kind               string   `json:"kind"`
	Subject            string   `json:"subject"`
	Schema             string   `json:"schema"`
	Table              string   `json:"table"`
	Scope              string   `json:"row_scope"`
	Read               []string `json:"read"`
	Metadata           []string `json:"metadata"`
	Purpose            string   `json:"purpose"`
	ValidFrom          int64    `json:"valid_from"`
	ExpiresAt          int64    `json:"expires_at"`
}

func (tc *TablePolicyController) AccessEnabled() bool {
	return tc != nil && tc.manager != nil && tc.manager.AccessRequests() != nil
}

// AccessRequest uses the authenticated tenant. IDs, reviewer identity,
// generations and readiness are derived by the service, never by the applicant.
func (tc *TablePolicyController) AccessRequest(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !tc.AccessEnabled() {
		writeAccessError(c, approval.ErrUnavailable)
		return
	}
	caller := security.CallerFromGin(c)
	if caller == nil || caller.TenantID == "" || caller.UserID == "" {
		writeAccessError(c, approval.ErrDenied)
		return
	}
	ctx := security.WithApprovalActor(c.Request.Context(), caller)
	store := tc.manager.AccessRequests()
	id := c.Param("id")
	var result approval.Request
	var err error
	status := http.StatusOK
	switch {
	case c.Request.Method == http.MethodGet && id != "":
		result, err = store.Get(ctx, id)
	case c.Request.Method == http.MethodPost && id == "":
		var in accessProposal
		if decodeTablePolicyRequest(c, &in) != nil || len(in.Read) == 0 || in.ExpectedGeneration < 1 {
			writeAccessError(c, approval.ErrInvalid)
			return
		}
		proposal := approval.Proposal{Purpose: in.Purpose, ValidFrom: in.ValidFrom, ExpiresAt: in.ExpiresAt,
			Target: approval.Target{Tenant: caller.TenantID, Subject: in.Subject, Kind: in.Kind, Source: in.Source,
				Schema: in.Schema, Table: in.Table, RowScope: in.Scope},
			Columns: approval.Columns{Read: in.Read, Metadata: in.Metadata}}
		ctx = security.WithExpectedBinding(ctx, in.ExpectedGeneration, in.ExpiresAt-in.ValidFrom)
		result, err = store.Submit(ctx, proposal)
		status = http.StatusCreated
	case c.Request.Method == http.MethodPost && id != "":
		var change struct {
			Version int64 `json:"expected_version"`
		}
		if decodeTablePolicyRequest(c, &change) != nil || change.Version < 1 {
			writeAccessError(c, approval.ErrInvalid)
			return
		}
		switch c.Param("action") {
		case "approve", "reject":
			result, err = store.Review(ctx, id, change.Version, c.Param("action") == "approve")
		case "activate":
			result, err = store.Activate(ctx, id, change.Version)
		case "withdraw":
			result, err = store.Withdraw(ctx, id, change.Version)
		case "revoke":
			result, err = store.Revoke(ctx, id, change.Version)
		default:
			err = approval.ErrInvalid
		}
	default:
		err = approval.ErrInvalid
	}
	if err != nil {
		writeAccessError(c, err)
		return
	}
	security.RecordAccessBinding(ctx, result.ID, result.Proposal.Target.Source)
	c.JSON(status, accessView(result))
}
func accessView(result approval.Request) gin.H {
	p := result.Proposal
	return gin.H{"id": result.ID, "version": result.Version, "state": result.State,
		"requester": result.Requester, "reviewer": result.Reviewer, "submitted_at": result.SubmittedAt,
		"reviewed_at": result.ReviewedAt, "tenant_id": p.Target.Tenant, "source_id": p.Target.Source,
		"subject": p.Target.Subject, "kind": p.Target.Kind, "schema": p.Target.Schema, "table": p.Target.Table,
		"row_scope": p.Target.RowScope, "read": p.Columns.Read, "metadata": p.Columns.Metadata, "purpose": p.Purpose,
		"valid_from": p.ValidFrom, "expires_at": p.ExpiresAt}
}

func writeAccessError(c *gin.Context, err error) {
	status, code := http.StatusServiceUnavailable, "ACCESS_REVIEW_UNAVAILABLE"
	switch {
	case errors.Is(err, approval.ErrInvalid):
		status, code = http.StatusBadRequest, "INVALID_ACCESS_REQUEST"
	case errors.Is(err, approval.ErrDenied):
		status, code = http.StatusNotFound, "ACCESS_REQUEST_UNAVAILABLE"
	case errors.Is(err, approval.ErrConflict):
		status, code = http.StatusConflict, "ACCESS_REQUEST_CONFLICT"
	}
	c.JSON(status, gin.H{"code": code})
}

// AccessCatalog exposes the intersection of role and individual assignment.
// Filter expressions and the administrative policy stay server-side.
func (tc *TablePolicyController) AccessCatalog(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !tc.AccessEnabled() {
		writeAccessError(c, approval.ErrUnavailable)
		return
	}
	caller := security.CallerFromGin(c)
	if caller == nil || caller.TenantID == "" || caller.UserID == "" {
		writeAccessError(c, approval.ErrDenied)
		return
	}
	ctx := security.WithApprovalActor(c.Request.Context(), caller)
	snapshot := tc.manager.CurrentSnapshot()
	options := make([]gin.H, 0)
	for id, source := range snapshot.Config.DataSources {
		if source.Approval == nil {
			continue
		}
		for _, b := range source.Approval.Bindings {
			target := b.Target(id)
			if target.Tenant != caller.TenantID {
				continue
			}
			sponsor := b.Sponsor
			if target.Kind == "member" {
				sponsor = target.Subject
			}
			review := b.Reviewer == caller.UserID && security.CallerHasRole(caller.Roles, "access_reviewer")
			request := sponsor == caller.UserID && security.CallerHasRole(caller.Roles, "access_requester")
			if !review && !request {
				continue
			}
			if len(options) >= 100 {
				writeAccessError(c, approval.ErrUnavailable)
				return
			}
			current, err := tc.manager.AccessRequests().Lookup(ctx, target)
			if err != nil {
				writeAccessError(c, err)
				return
			}
			metadata := []string{}
			if len(b.Rule.Metadata) > 0 {
				metadata = b.Rule.Metadata[0].Columns
			}
			option := gin.H{"generation": max(1, source.Approval.Generation), "source_id": id, "kind": target.Kind, "subject": target.Subject, "tenant_id": target.Tenant,
				"schema": target.Schema, "table": target.Table, "row_scope": target.RowScope,
				"read": b.Rule.Read[0].Columns, "metadata": metadata, "max_seconds": b.MaxSeconds,
				"can_review": review, "can_request": request}
			if current.ID != "" {
				option["request"] = accessView(current)
			}
			options = append(options, option)
		}
	}
	if tc.manager.Status().Revision != snapshot.Revision || !tc.manager.Status().Fresh {
		writeAccessError(c, approval.ErrUnavailable)
		return
	}
	c.JSON(http.StatusOK, gin.H{"bindings": options, "revision": snapshot.Revision})
}
