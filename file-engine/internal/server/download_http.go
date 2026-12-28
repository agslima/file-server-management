package server

import (
	"io"
	"net/http"

	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/authz"
	"github.com/agslima/file-server-management/file-engine/internal/observability"
)

func (h *HTTPServer) handleDownload(w http.ResponseWriter, r *http.Request) {
	a, err := h.Verifier.ParseAuthContext(r.Header.Get("Authorization"))
	if err != nil {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	rawPath := r.URL.Query().Get("path")
	if rawPath == "" {
		http.Error(w, "missing path", http.StatusBadRequest)
		return
	}

	normalizedPath, err := authz.NormalizePath(rawPath)
	if err != nil {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}

	tenantID, err := authz.TenantFromPath(normalizedPath)
	if err != nil {
		http.Error(w, "invalid path", http.StatusBadRequest)
		return
	}
	if h.Tenants == nil {
		http.Error(w, "tenant resolution unavailable", http.StatusServiceUnavailable)
		return
	}
	member, err := h.Tenants.UserHasTenant(r.Context(), a.UserID, tenantID)
	if err != nil {
		http.Error(w, "tenant resolution unavailable", http.StatusServiceUnavailable)
		return
	}
	if !member || !auth.CanAccess(r.Context(), a, normalizedPath, auth.PermRead, h.ACLStore) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	rc, err := h.Storage.Open(r.Context(), normalizedPath)
	if err != nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	defer func() { _ = rc.Close() }()

	w.Header().Set("Content-Type", "application/octet-stream")
	n, _ := io.Copy(w, rc)
	observability.DefaultMetrics.AddTenantDownloadedBytes(tenantID, n)
}
