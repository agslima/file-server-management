package server

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/services"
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
	case http.MethodPatch:
		h.handlePublicationReconciliation(w, r, actor)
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

// PATCH makes reconciliation distinct from POST retirement even on older
// servers that ignore unknown JSON fields. The caller never supplies a stage.
func (h *HTTPServer) handlePublicationReconciliation(w http.ResponseWriter, r *http.Request, a auth.AuthContext) {
	actor := a.EffectiveActorID()
	var body struct {
		Path      string `json:"path"`
		Operation string `json:"operation_id"`
		Action    string `json:"action"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&body) != nil || decoder.Decode(new(any)) != io.EOF || !validReconciliationAction(body.Action, body.Operation) {
		http.Error(w, "invalid reconciliation request", http.StatusBadRequest)
		return
	}
	if actor == "" || h.UploadAuditor == nil {
		http.Error(w, "reconciliation unavailable", http.StatusServiceUnavailable)
		return
	}
	authn, err := h.authorizeUploadPath(r.Context(), a, body.Path, requestCorrelationID(r))
	if err != nil {
		h.mapUploadAuthError(w, r, err)
		return
	}
	req := services.ReconciliationRequest{Actor: actor, Target: authn.normalized, Operation: body.Operation, CorrelationID: authn.correlationID}
	result, err := h.reconciliationResponse(r, req, body.Action)
	outcome := "success"
	if err != nil {
		outcome = "blocked"
	} else if decision, ok := result.(services.ReconciliationResult); ok && decision.CleanupPending {
		outcome = "cleanup_pending"
	}
	h.UploadAuditor.EmitTaskEvent(r.Context(), "upload.reconciliation", "", authn.correlationID, authn.normalized, map[string]string{
		"actor_id": actor, "tenant_id": authn.tenantID, "operation_id": body.Operation, "action": body.Action, "outcome": outcome,
	})
	if err != nil {
		http.Error(w, "operation unavailable or evidence insufficient", http.StatusConflict)
		return
	}
	w.Header().Set(headerContentType, mediaTypeJSON)
	if body.Action == "retire_unpublished" && outcome == "cleanup_pending" {
		w.WriteHeader(http.StatusAccepted)
	}
	_ = json.NewEncoder(w).Encode(result)
}

func validReconciliationAction(action, operation string) bool {
	switch action {
	case "inspect", "inspect_stages", "stage_usage":
		return operation == ""
	case "confirm", "close_unpublished", "retire_unpublished", "abandon_stage", "rebind_stage_policy":
		return operation != ""
	default:
		return false
	}
}

func (h *HTTPServer) reconciliationResponse(r *http.Request, req services.ReconciliationRequest, action string) (any, error) {
	switch action {
	case "stage_usage":
		return h.Uploads.StageCapacity(r.Context(), req.Target)
	case "inspect_stages":
		stages, err := h.Uploads.InspectStages(r.Context(), req.Target)
		return map[string][]services.StageSummary{"stages": stages}, err
	case "rebind_stage_policy":
		err := h.Uploads.RebindStagePolicy(r.Context(), req)
		return map[string]string{"operation_id": req.Operation, "status": "rebound"}, err
	case "abandon_stage":
		err := h.Uploads.AbandonStage(r.Context(), req)
		return map[string]string{"operation_id": req.Operation, "state": "abandoned"}, err
	case "inspect":
		ids, err := h.Uploads.UncertainOperations(r.Context(), req.Target)
		return map[string][]string{"operation_ids": ids}, err
	}
	return h.Uploads.ReconcilePublication(r.Context(), req, action)
}
