package controller

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/auditlog"
	"github.com/RhinoLink-Tech/data-fabric/internal/middleware"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	"github.com/RhinoLink-Tech/data-fabric/internal/security/approval"
	"github.com/gin-gonic/gin"
)

type exportWindow struct{ from, to time.Time }

var exportTime = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:[.][0-9]{1,3})?Z$`)

// Decode exactly two distinct keys. A duplicate boundary must never silently
// override the range shown to the operator.
func parseExportWindow(r io.Reader) (exportWindow, error) {
	var w exportWindow
	d := json.NewDecoder(r)
	first, err := d.Token()
	if err != nil || first != json.Delim('{') {
		return w, approval.ErrInvalid
	}
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return w, approval.ErrInvalid
		}
		var raw string
		if d.Decode(&raw) != nil || !exportTime.MatchString(raw) {
			return w, approval.ErrInvalid
		}
		at, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil || at.Year() < 1000 {
			return w, approval.ErrInvalid
		}
		switch {
		case k == "from" && w.from.IsZero():
			w.from = at
		case k == "to" && w.to.IsZero():
			w.to = at
		default:
			return w, approval.ErrInvalid
		}
	}
	last, err := d.Token()
	if err != nil || last != json.Delim('}') || d.Decode(&struct{}{}) != io.EOF || w.from.IsZero() || w.to.IsZero() || !w.to.After(w.from) || w.to.Sub(w.from) > 31*24*time.Hour {
		return w, approval.ErrInvalid
	}
	return w, nil
}

// ExportAccessHistory requires an explicit additional entitlement. Deliver no
// bytes until the separate synchronous preparation receipt is durable.
func (ac *AuditController) ExportAccessHistory(policy *TablePolicyController) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		c.Header("X-Content-Type-Options", "nosniff")
		actor := auditReader(c, policy)
		if actor == nil || !security.CallerHasRole(actor.Roles, "access_audit_exporter") {
			writeAccessError(c, approval.ErrDenied)
			return
		}
		if c.ContentType() != "application/json" {
			writeAccessError(c, approval.ErrInvalid)
			return
		}
		window, err := parseExportWindow(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
		if err != nil {
			writeAccessError(c, err)
			return
		}
		report, err := ac.accessReport(c, policy, actor, auditlog.Filter{From: &window.from, To: &window.to})
		if err != nil {
			writeAccessError(c, err)
			return
		}
		body, records, err := report.csv(window)
		if err != nil {
			writeAccessError(c, approval.ErrUnavailable)
			return
		}
		reason := "export_prepared"
		if report.truncated {
			reason = "export_truncated"
		}
		receipt := auditlog.Event{
			TenantID: actor.TenantID, ActorID: actor.UserID, AccessRequestID: report.review.RequestID, DataSourceID: report.review.SourceID,
			Transport: "rest", Operation: "access.audit.export", Decision: auditlog.DecisionAllow, ReasonCode: reason, Outcome: "success",
			ExportFrom: &window.from, ExportTo: &window.to, RowsReturned: int64(records), CorrelationID: auditCorrelationID(c),
		}
		ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
		defer cancel()
		if err := ac.store.Record(ctx, receipt); err != nil {
			middleware.RecordAuditPersistenceFailure("rest")
			slog.ErrorContext(ctx, "failed to persist audit export preparation")
			writeAccessError(c, approval.ErrUnavailable)
			return
		}
		c.Header("Content-Disposition", `attachment; filename="access-audit.csv"`)
		c.Header("X-Audit-Coverage", "observed_only")
		c.Header("X-Audit-Truncated", strconv.FormatBool(report.truncated))
		c.Data(http.StatusOK, "text/csv; charset=utf-8", body)
	}
}

// Values outside the identifier grammar are omitted. CSV quoting alone does
// not prevent spreadsheet formula execution. No free-form event fields,
// client correlation IDs, raw statements or approval purposes are exported.
var exportIdentifier = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_|@.:-]{0,254}$`)
var exportOperation = regexp.MustCompile(`^(?:[A-Z]+ /api/v1/[a-zA-Z0-9_:/.-]+|tools/call [a-zA-Z0-9_]+|tools/list|access\.audit\.export)$`)

func exportKey(s string) string {
	if exportIdentifier.MatchString(s) {
		return s
	}
	return ""
}

func (r accessReport) csv(w exportWindow) ([]byte, int, error) {
	var buf bytes.Buffer
	writer := csv.NewWriter(&buf)
	writer.UseCRLF = true
	header := []string{
		"kind", "request_id", "source_id", "subject", "schema", "table", "row_scope",
		"read_columns", "metadata_columns", "from_utc", "to_utc", "coverage", "truncated",
		"at_utc", "actor", "state", "version", "transport", "operation", "decision", "outcome", "policy_revision", "event_id",
	}
	if err := writer.Write(header); err != nil {
		return nil, 0, err
	}
	format := func(at time.Time) string { return at.UTC().Format(time.RFC3339Nano) }
	request := r.review
	record := func(kind string) []string {
		return []string{
			kind, request.RequestID, request.SourceID, request.Subject, request.Schema, request.Table, request.Scope,
			"", "", format(w.from), format(w.to), "observed_only", strconv.FormatBool(r.truncated),
		}
	}
	// History verifies every identifier and column against the approved
	// proposal grammar. List the granted fields once, even for an empty window.
	scope := record("scope")
	scope[7], scope[8] = strings.Join(request.Read, "|"), strings.Join(request.Metadata, "|")
	if err := writer.Write(append(scope, make([]string, len(header)-len(scope))...)); err != nil {
		return nil, 0, err
	}
	count := 0
	for _, step := range request.Steps {
		at := time.Unix(step.At, 0).UTC()
		if at.Before(w.from) || !at.Before(w.to) {
			continue
		}
		row := append(record("review"), format(at), exportKey(step.Actor), exportKey(string(step.State)), strconv.FormatInt(step.Version, 10), "", "", "", "", "", "")
		if err := writer.Write(row); err != nil {
			return nil, 0, err
		}
		count++
	}
	for _, e := range r.events {
		op := ""
		if exportOperation.MatchString(e.Operation) {
			op = e.Operation
		}
		row := append(record("observation"),
			format(e.OccurredAt), exportKey(e.ActorID), "", "", middleware.AuditTransportLabel(e.Transport),
			op, exportKey(e.Decision), exportKey(e.Outcome), exportKey(e.PolicyRevision), exportKey(e.ID))
		if err := writer.Write(row); err != nil {
			return nil, 0, err
		}
		count++
	}
	writer.Flush()
	return buf.Bytes(), count, writer.Error()
}
