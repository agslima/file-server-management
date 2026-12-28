package server

import (
	"encoding/json"
	"net/http"
)

func (h *HTTPServer) handleUploadRetirements(w http.ResponseWriter, r *http.Request) {
	actor, ok := h.requireAdmin(w, r)
	if !ok {
		return
	}
	if h.Uploads == nil {
		http.Error(w, "upload pipeline unavailable", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		backlog, err := h.Uploads.RetirementBacklog(r.Context())
		if err != nil {
			http.Error(w, "retirement inventory unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set(headerContentType, mediaTypeJSON)
		_ = json.NewEncoder(w).Encode(backlog)
	case http.MethodPost:
		var req struct {
			Path      string `json:"path"`
			Operation string `json:"operation_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req); err != nil || req.Operation == "" {
			http.Error(w, "invalid retirement request", http.StatusBadRequest)
			return
		}
		authn, err := h.authorizeUploadPath(r.Context(), actor, req.Path, requestCorrelationID(r))
		if err != nil {
			h.mapUploadAuthError(w, r, err)
			return
		}
		meta, err := h.Uploads.RetryRetirement(r.Context(), actor.EffectiveActorID(), authn.normalized, req.Operation)
		if err != nil {
			http.Error(w, "operation unavailable or requires reconciliation", http.StatusConflict)
			return
		}
		meta.Replayed = true
		if h.writePendingCleanup(w, r, meta, "", authn.correlationID) {
			return
		}
		w.Header().Set(headerContentType, mediaTypeJSON)
		_ = json.NewEncoder(w).Encode(map[string]string{"operation_id": meta.OperationID, "status": "completed"})
	default:
		http.Error(w, methodNotAllowedMessage, http.StatusMethodNotAllowed)
	}
}
