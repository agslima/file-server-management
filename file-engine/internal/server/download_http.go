package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/authz"
	"github.com/agslima/file-server-management/file-engine/internal/observability"
	"github.com/agslima/file-server-management/file-engine/internal/readaudit"
)

func (h *HTTPServer) handleDownload(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	audit := readaudit.Download{Sink: h.DownloadAuditor, Transport: "http", ID: requestCorrelationID(r)}
	a, err := h.Verifier.ParseAuthContext(r.Header.Get("Authorization"))
	if err != nil {
		audit.Deny(ctx, "authentication")
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	audit.Actor = a
	rawPath := r.URL.Query().Get("path")
	if rawPath == "" {
		audit.Deny(ctx, "invalid_path")
		http.Error(w, "missing path", http.StatusBadRequest)
		return
	}

	normalizedPath, err := authz.NormalizePath(rawPath)
	if err != nil {
		audit.Deny(ctx, "invalid_path")
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}

	audit.Path = normalizedPath
	tenantID, err := authz.TenantFromPath(normalizedPath)
	if err != nil {
		audit.Deny(ctx, "invalid_path")
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	if h.Tenants == nil {
		audit.Fail(ctx, "tenant_resolution")
		h.downloadTenantUnavailable(w, r, a, tenantID, nil)
		return
	}
	member, err := h.Tenants.UserHasTenant(r.Context(), a.UserID, tenantID)
	if err != nil {
		audit.Fail(ctx, "tenant_resolution")
		h.downloadTenantUnavailable(w, r, a, tenantID, err)
		return
	}
	if !member || !auth.CanAccess(r.Context(), a, normalizedPath, auth.PermRead, h.ACLStore) {
		audit.Deny(ctx, "access")
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	audit.Tenant = tenantID
	audit.Attempt(ctx)
	rc, err := h.Storage.Open(r.Context(), normalizedPath)
	if err != nil {
		audit.Fail(ctx, "open")
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	defer func() { _ = rc.Close() }()

	w.Header().Set("Content-Type", "application/octet-stream")
	n, err := io.Copy(w, rc)
	observability.DefaultMetrics.AddTenantDownloadedBytes(tenantID, n)
	if err == nil {
		err = ctx.Err()
	}
	if err == nil {
		audit.Complete(ctx)
		return
	}
	audit.Fail(ctx, "transfer")
	if h.Log != nil {
		h.Log.Event("error", "download.copy_failed", map[string]any{
			"tenant_id":      tenantID,
			"actor_id":       a.EffectiveActorID(),
			"correlation_id": requestCorrelationID(r),
			"bytes_sent":     n,
			"error":          downloadCopyError(err),
		})
	}
	if n > 0 {
		// A normal return would signal successful completion of a truncated body.
		panic(http.ErrAbortHandler)
	}
	w.Header().Del("Content-Type")
	http.Error(w, "download failed", http.StatusInternalServerError)
}

// Only log known error messages. Storage errors can include private paths.
func downloadCopyError(err error) string {
	for _, cause := range []error{io.ErrUnexpectedEOF, io.ErrShortWrite, io.ErrClosedPipe, context.Canceled, context.DeadlineExceeded, http.ErrHandlerTimeout} {
		if errors.Is(err, cause) {
			return cause.Error()
		}
	}
	return fmt.Sprintf("%T", err)
}

func (h *HTTPServer) downloadTenantUnavailable(w http.ResponseWriter, r *http.Request, a auth.AuthContext, tenantID string, err error) {
	if h.Log != nil {
		// Resolver errors may contain sensitive database details.
		reason := "lookup_failed"
		switch {
		case err == nil:
			reason = "resolver_missing"
		case errors.Is(err, context.DeadlineExceeded):
			reason = "deadline_exceeded"
		case errors.Is(err, context.Canceled):
			reason = "canceled"
		}
		h.Log.Event("error", "download.tenant_resolution_failed", map[string]any{
			"tenant_id":      tenantID,
			"actor_id":       a.EffectiveActorID(),
			"correlation_id": requestCorrelationID(r),
			"reason":         reason,
		})
	}
	http.Error(w, "tenant resolution unavailable", http.StatusServiceUnavailable)
}
