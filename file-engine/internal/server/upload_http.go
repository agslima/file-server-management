package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/authz"
	"github.com/agslima/file-server-management/file-engine/internal/observability"
	"github.com/agslima/file-server-management/file-engine/internal/security"
	"github.com/agslima/file-server-management/file-engine/internal/services"
)

const (
	uploadUnavailableMessage = "upload pipeline unavailable"
	methodNotAllowedMessage  = "method not allowed"
	headerIdempotencyKey     = "X-Idempotency-Key"
	headerContentType        = "Content-Type"
	mediaTypeJSON            = "application/json"
	uploadPathPrefix         = "/v1/uploads/"
)

type UploadAuditEmitter interface {
	EmitTaskEvent(ctx context.Context, event, taskID, correlationID, message string, metadata ...map[string]string)
}

type uploadAuthContext struct {
	authCtx       auth.AuthContext
	normalized    string
	tenantID      string
	correlationID string
}

func (h *HTTPServer) handleUpload(w http.ResponseWriter, r *http.Request) {
	if h.Uploads == nil {
		h.writeUploadError(w, r, http.StatusServiceUnavailable, "upload_unavailable", uploadUnavailableMessage, "")
		return
	}
	start := time.Now()
	ctx := r.Context()
	authn, err := h.authorizeUploadRequest(r, r.URL.Query().Get("path"))
	if err != nil {
		h.mapUploadAuthError(w, r, err)
		return
	}
	ctx = context.WithValue(ctx, uploadCorrelationIDKey{}, authn.correlationID)

	if !h.allowTenantRequest(authn.tenantID, authn.authCtx.UserID) {
		observability.DefaultMetrics.IncRateLimitBlock("request", "tenant_or_actor_rps")
		h.emitUploadAudit(ctx, "upload.throttled", authn.correlationID, authn.normalized, authn.tenantID)
		h.writeUploadError(w, r, http.StatusTooManyRequests, "rate_limited", "rate limit exceeded", authn.tenantID)
		return
	}
	release, ok := h.acquireUploadConcurrency(authn.tenantID, authn.authCtx.UserID)
	if !ok {
		observability.DefaultMetrics.IncRateLimitBlock("concurrency", "tenant_or_actor_uploads")
		h.emitUploadAudit(ctx, "upload.throttled", authn.correlationID, authn.normalized, authn.tenantID)
		h.writeUploadError(w, r, http.StatusTooManyRequests, "concurrency_limited", "too many concurrent uploads", authn.tenantID)
		return
	}
	defer release()

	r.Body = http.MaxBytesReader(w, r.Body, h.MaxUploadBytes)
	if h.UploadTimeout > 0 {
		var cancel func()
		ctx, cancel = context.WithTimeout(ctx, h.UploadTimeout)
		defer cancel()
	}
	idk := strings.TrimSpace(r.Header.Get(headerIdempotencyKey))
	meta, err := h.Uploads.UploadStream(services.WithPublicationActor(ctx, authn.authCtx.EffectiveActorID()), authn.normalized, r.Body, idk)
	if err != nil {
		h.writeUploadError(w, r, mapUploadServiceErrorToStatus(err), "upload_failed", err.Error(), authn.tenantID)
		return
	}
	observability.DefaultMetrics.ObserveUploadDurationMs(time.Since(start).Milliseconds())
	if !meta.Replayed {
		observability.DefaultMetrics.AddTenantUploadedBytes(authn.tenantID, meta.Size)
	}
	if h.writePendingCleanup(w, r, meta, "", authn.correlationID) {
		return
	}
	if !meta.Replayed {
		h.emitUploadAudit(ctx, "upload.direct.completed", authn.correlationID, authn.normalized, authn.tenantID)
	}
	w.WriteHeader(http.StatusCreated)
}

func (h *HTTPServer) handleUploadInitiate(w http.ResponseWriter, r *http.Request) {
	if h.Uploads == nil {
		h.writeUploadError(w, r, http.StatusServiceUnavailable, "upload_unavailable", uploadUnavailableMessage, "")
		return
	}
	if r.Method != http.MethodPost {
		h.writeUploadError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", methodNotAllowedMessage, "")
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.writeUploadError(w, r, http.StatusBadRequest, "invalid_request", "invalid json body", "")
		return
	}
	authn, err := h.authorizeUploadRequest(r, req.Path)
	if err != nil {
		h.mapUploadAuthError(w, r, err)
		return
	}
	idk := strings.TrimSpace(r.Header.Get(headerIdempotencyKey))
	uploadID, err := h.Uploads.StartResumableUploadForActor(authn.normalized, idk, authn.authCtx.EffectiveActorID())
	if err != nil {
		h.writeUploadError(w, r, mapUploadServiceErrorToStatus(err), "initiate_failed", err.Error(), authn.tenantID)
		return
	}
	h.emitUploadAudit(r.Context(), "upload.initiated", authn.correlationID, authn.normalized, authn.tenantID)
	w.Header().Set(headerContentType, mediaTypeJSON)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"upload_id":      uploadID,
		"upload_url":     uploadPathPrefix + uploadID + ":chunk",
		"staging_token":  uploadID,
		"target_path":    authn.normalized,
		"correlation_id": authn.correlationID,
	})
}

func (h *HTTPServer) handleUploadChunk(w http.ResponseWriter, r *http.Request) {
	if h.Uploads == nil {
		h.writeUploadError(w, r, http.StatusServiceUnavailable, "upload_unavailable", uploadUnavailableMessage, "")
		return
	}
	if r.Method != http.MethodPut {
		h.writeUploadError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", methodNotAllowedMessage, "")
		return
	}
	uploadID := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, uploadPathPrefix), ":chunk"))
	if uploadID == "" {
		h.writeUploadError(w, r, http.StatusBadRequest, "invalid_request", "upload id is required", "")
		return
	}
	authn, err := h.authorizeUploadSessionRequest(r, uploadID, "")
	if err != nil {
		h.mapUploadAuthError(w, r, err)
		return
	}
	offset := int64(0)
	if raw := strings.TrimSpace(r.URL.Query().Get("offset")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			h.writeUploadError(w, r, http.StatusBadRequest, "invalid_request", "offset must be a non-negative integer", "")
			return
		}
		offset = parsed
	}
	payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, h.MaxUploadBytes))
	if err != nil {
		h.writeUploadError(w, r, http.StatusBadRequest, "invalid_request", "failed to read upload bytes", "")
		return
	}
	if err := h.Uploads.UploadChunk(uploadID, offset, payload); err != nil {
		h.writeUploadError(w, r, mapUploadServiceErrorToStatus(err), "chunk_failed", err.Error(), authn.tenantID)
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

func (h *HTTPServer) handleUploadComplete(w http.ResponseWriter, r *http.Request) {
	if h.Uploads == nil {
		h.writeUploadError(w, r, http.StatusServiceUnavailable, "upload_unavailable", uploadUnavailableMessage, "")
		return
	}
	if r.Method != http.MethodPost {
		h.writeUploadError(w, r, http.StatusMethodNotAllowed, "method_not_allowed", methodNotAllowedMessage, "")
		return
	}
	uploadID := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, uploadPathPrefix), ":complete"))
	if uploadID == "" {
		var req struct {
			UploadID string `json:"uploadId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || strings.TrimSpace(req.UploadID) == "" {
			h.writeUploadError(w, r, http.StatusBadRequest, "invalid_request", "upload id is required", "")
			return
		}
		uploadID = strings.TrimSpace(req.UploadID)
	}
	idk := strings.TrimSpace(r.Header.Get(headerIdempotencyKey))
	authn, err := h.authorizeUploadSessionRequest(r, uploadID, idk)
	if err != nil {
		h.mapUploadAuthError(w, r, err)
		return
	}
	meta, err := h.Uploads.FinalizeResumableUpload(services.WithPublicationActor(r.Context(), authn.authCtx.EffectiveActorID()), uploadID, idk)
	if err != nil {
		tenantID := meta.TenantID
		if tenantID == "" {
			tenantID = authn.tenantID
		}
		h.writeUploadError(w, r, completionStatus(err), "complete_failed", err.Error(), tenantID)
		return
	}
	correlationID := requestCorrelationID(r)
	if h.writePendingCleanup(w, r, meta, uploadID, correlationID) {
		return
	}
	if !meta.Replayed {
		h.emitUploadAudit(r.Context(), "upload.completed", correlationID, meta.Path, authn.tenantID)
	}
	w.Header().Set(headerContentType, mediaTypeJSON)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"upload_id":      uploadID,
		"path":           meta.Path,
		"stage_path":     meta.StagePath,
		"scan_status":    string(meta.ScanStatus),
		"checksum":       meta.Checksum,
		"correlation_id": correlationID,
		"status":         "completed",
	})
}

// A committed write must never be retried as a failed publication.
func (h *HTTPServer) writePendingCleanup(w http.ResponseWriter, r *http.Request, meta services.UploadMetadata, uploadID, correlationID string) bool {
	if !meta.CleanupPending {
		return false
	}
	if !meta.Replayed && h.UploadAuditor != nil {
		h.UploadAuditor.EmitTaskEvent(r.Context(), "upload.published_cleanup_pending", "", correlationID, meta.Path, map[string]string{
			"tenant_id": meta.TenantID, "path": meta.Path, "operation_id": meta.OperationID,
		})
	}
	body := map[string]string{
		"status": services.PublishedCleanupPending, "operation_id": meta.OperationID,
		"scan_status": string(meta.ScanStatus), "path": meta.Path, "checksum": meta.Checksum, "correlation_id": correlationID,
	}
	if uploadID != "" {
		body["upload_id"] = uploadID
		body["stage_path"] = meta.StagePath
	}
	w.Header().Set(headerContentType, mediaTypeJSON)
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(body)
	return true
}

type uploadCorrelationIDKey struct{}

func (h *HTTPServer) authorizeUploadRequest(r *http.Request, rawPath string) (uploadAuthContext, error) {
	a, err := h.parseUploadAuthContext(r)
	if err != nil {
		return uploadAuthContext{}, errors.New("unauthorized")
	}
	return h.authorizeUploadPath(r.Context(), a, rawPath, requestCorrelationID(r))
}

func (h *HTTPServer) authorizeUploadSessionRequest(r *http.Request, sessionID, idempotencyKey string) (uploadAuthContext, error) {
	a, err := h.parseUploadAuthContext(r)
	if err != nil {
		return uploadAuthContext{}, errors.New("unauthorized")
	}
	if h.Uploads == nil {
		return uploadAuthContext{}, errors.New(uploadUnavailableMessage)
	}
	targetPath, err := h.Uploads.ResolveResumablePath(services.WithPublicationActor(r.Context(), a.EffectiveActorID()), sessionID, idempotencyKey)
	if err != nil {
		return uploadAuthContext{}, errors.New("upload session not found")
	}
	return h.authorizeUploadPath(r.Context(), a, targetPath, requestCorrelationID(r))
}

func (h *HTTPServer) parseUploadAuthContext(r *http.Request) (auth.AuthContext, error) {
	if h.Verifier == nil {
		return auth.AuthContext{}, errors.New("unauthorized")
	}
	a, err := h.Verifier.ParseAuthContext(r.Header.Get("Authorization"))
	if err != nil {
		return auth.AuthContext{}, errors.New("unauthorized")
	}
	return a, nil
}

func (h *HTTPServer) authorizeUploadPath(ctx context.Context, a auth.AuthContext, rawPath, correlationID string) (uploadAuthContext, error) {
	normalizedPath, err := security.NormalizeTenantPath(rawPath)
	if err != nil {
		return uploadAuthContext{}, errors.New("invalid path")
	}
	if !auth.CanAccess(ctx, a, normalizedPath, auth.PermWrite, h.ACLStore) {
		return uploadAuthContext{}, errors.New("forbidden")
	}
	tenantID, err := authz.TenantFromPath(normalizedPath)
	if err != nil {
		return uploadAuthContext{}, errors.New("invalid path")
	}
	tenantResolver := h.Tenants
	if tenantResolver == nil {
		tenantResolver = auth.NewDenyAllTenantResolver()
	}
	allowed, err := tenantResolver.UserHasTenant(ctx, a.UserID, tenantID)
	if err != nil {
		return uploadAuthContext{}, errors.New("tenant resolution failed")
	}
	if !allowed {
		return uploadAuthContext{}, errors.New("tenant access denied")
	}
	return uploadAuthContext{authCtx: a, normalized: normalizedPath, tenantID: tenantID, correlationID: correlationID}, nil
}

func (h *HTTPServer) mapUploadAuthError(w http.ResponseWriter, r *http.Request, err error) {
	msg := strings.ToLower(strings.TrimSpace(err.Error()))
	switch msg {
	case "unauthorized":
		h.writeUploadError(w, r, http.StatusUnauthorized, "unauthorized", "unauthorized", "")
	case uploadUnavailableMessage:
		h.writeUploadError(w, r, http.StatusServiceUnavailable, "upload_unavailable", msg, "")
	case "upload session not found":
		h.writeUploadError(w, r, http.StatusNotFound, "not_found", msg, "")
	case "forbidden", "tenant access denied":
		h.writeUploadError(w, r, http.StatusForbidden, "tenant_mapping_denied", msg, "")
	case "tenant resolution failed":
		h.writeUploadError(w, r, http.StatusInternalServerError, "tenant_resolution_failed", msg, "")
	default:
		h.writeUploadError(w, r, http.StatusBadRequest, "invalid_request", msg, "")
	}
}

func (h *HTTPServer) writeUploadError(w http.ResponseWriter, r *http.Request, statusCode int, reason, message, tenantID string) {
	w.Header().Set(headerContentType, mediaTypeJSON)
	w.WriteHeader(statusCode)
	requestID := requestCorrelationID(r)
	errorCode := "UPLOAD_ERROR"
	retryable := false
	if statusCode == http.StatusTooManyRequests {
		errorCode = "THROTTLED"
		retryable = true
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"code":           errorCode,
			"reason":         reason,
			"message":        message,
			"tenant_id":      tenantID,
			"request_id":     requestID,
			"correlation_id": requestID,
			"retryable":      retryable,
		},
	})
}

func completionStatus(err error) int {
	if services.IsAdmissionThrottle(err) {
		return http.StatusTooManyRequests
	}
	status := mapUploadServiceErrorToStatus(err)
	if status == http.StatusTooManyRequests {
		return http.StatusFailedDependency
	}
	return status
}

func mapUploadServiceErrorToStatus(err error) int {
	if err == nil {
		return http.StatusOK
	}
	msg := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, services.ErrSessionSealed), errors.Is(err, services.ErrPublicationUncertain), errors.Is(err, services.ErrPublicationClosed):
		return http.StatusConflict
	case strings.Contains(msg, "not found"):
		return http.StatusNotFound
	case strings.Contains(msg, "idempotency key"):
		return http.StatusConflict
	case strings.Contains(msg, "offset"):
		return http.StatusConflict
	case strings.Contains(msg, "quota"), strings.Contains(msg, "rate limit"):
		return http.StatusTooManyRequests
	case strings.Contains(msg, "malware"):
		return http.StatusForbidden
	default:
		return http.StatusFailedDependency
	}
}

func requestCorrelationID(r *http.Request) string {
	requestID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
	if requestID != "" {
		return requestID
	}
	correlationID := strings.TrimSpace(r.Header.Get("X-Correlation-Id"))
	if correlationID != "" {
		return correlationID
	}
	return "req-unknown"
}

func (h *HTTPServer) emitUploadAudit(ctx context.Context, event, correlationID, path, tenantID string) {
	if h.UploadAuditor == nil {
		return
	}
	h.UploadAuditor.EmitTaskEvent(ctx, event, "", correlationID, path, map[string]string{
		"tenant_id": tenantID,
		"path":      path,
	})
}

func (h *HTTPServer) allowTenantRequest(tenant, actor string) bool {
	h.rateMu.Lock()
	defer h.rateMu.Unlock()
	if h.rateByTenant == nil {
		h.rateByTenant = map[string]int{}
	}
	if h.rateByActor == nil {
		h.rateByActor = map[string]int{}
	}
	now := time.Now()
	if now.After(h.rateReset) {
		h.rateByTenant = map[string]int{}
		h.rateByActor = map[string]int{}
		h.rateReset = now.Add(time.Second)
	}
	h.rateByTenant[tenant]++
	h.rateByActor[actor]++
	return h.rateByTenant[tenant] <= 40 && h.rateByActor[actor] <= 20
}

func (h *HTTPServer) acquireUploadConcurrency(tenant, actor string) (func(), bool) {
	select {
	case h.sem <- struct{}{}:
	default:
		return nil, false
	}
	h.rateMu.Lock()
	if h.concurrentByTenant == nil {
		h.concurrentByTenant = map[string]int{}
	}
	if h.concurrentByActor == nil {
		h.concurrentByActor = map[string]int{}
	}
	h.concurrentByTenant[tenant]++
	h.concurrentByActor[actor]++
	ok := h.concurrentByTenant[tenant] <= 8 && h.concurrentByActor[actor] <= 4
	if !ok {
		h.concurrentByTenant[tenant]--
		h.concurrentByActor[actor]--
		h.rateMu.Unlock()
		<-h.sem
		return nil, false
	}
	h.rateMu.Unlock()
	return func() {
		h.rateMu.Lock()
		h.concurrentByTenant[tenant]--
		h.concurrentByActor[actor]--
		h.rateMu.Unlock()
		<-h.sem
	}, true
}
