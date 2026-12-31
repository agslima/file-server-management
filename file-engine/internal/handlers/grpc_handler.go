package handlers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"sync"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/agslima/file-server-management/file-engine/internal/adapters/queue/redisq"
	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/authz"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
	"github.com/agslima/file-server-management/file-engine/internal/observability"
	"github.com/agslima/file-server-management/file-engine/internal/readaudit"
	"github.com/agslima/file-server-management/file-engine/internal/services"
	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

const (
	msgMissingAuthContext     = "missing auth context"
	msgInvalidPath            = "invalid path"
	msgTenantScopedPath       = "path must be tenant-scoped"
	msgTenantResolutionFailed = "tenant resolution failed"
	eventAuthDecisionDenied   = "auth.decision.denied"
	msgTenantAccessDenied     = "tenant access denied"
	msgTaskNotFound           = "task not found"
)

type TaskQueue interface {
	EnqueueCreateFolder(ctx context.Context, parentPath, folderName, requestedBy, correlationID string) (string, error)
	GetStatus(ctx context.Context, id string) (*redisq.TaskStatus, error)
}

type GRPCHandler struct {
	pb.UnimplementedFileEngineServer

	queue           TaskQueue
	objects         *services.ObjectService
	uploads         *services.UploadService
	acl             auth.ACLStore
	tenantResolver  auth.TenantResolver
	log             *logger.Logger
	auditor         AuditEmitter
	rateMu          sync.Mutex
	enqueueByTenant map[string]int
	enqueueByActor  map[string]int
	enqueueReset    time.Time
}

type AuditEmitter interface {
	EmitTaskEvent(ctx context.Context, event, taskID, correlationID, message string, metadata ...map[string]string)
}

type noopAuditEmitter struct{}

func (noopAuditEmitter) EmitTaskEvent(context.Context, string, string, string, string, ...map[string]string) {
	// Discard events when the handler was constructed without an audit emitter.
}

func NewGRPCHandler(q TaskQueue, obj *services.ObjectService, uploads *services.UploadService, acl auth.ACLStore, tenantResolver auth.TenantResolver, logg *logger.Logger, auditor AuditEmitter) *GRPCHandler {
	if tenantResolver == nil {
		tenantResolver = auth.NewDenyAllTenantResolver()
	}
	if logg == nil {
		logg = logger.New("info")
	}
	if auditor == nil {
		auditor = noopAuditEmitter{}
	}
	return &GRPCHandler{queue: q, objects: obj, uploads: uploads, acl: acl, tenantResolver: tenantResolver, log: logg, auditor: auditor, enqueueByTenant: map[string]int{}, enqueueByActor: map[string]int{}, enqueueReset: time.Now().Add(time.Second)}
}

// CreateFolder stays async via task queue (worker executes).
func (h *GRPCHandler) CreateFolder(ctx context.Context, req *pb.CreateFolderRequest) (*pb.CreateFolderResponse, error) {
	authCtx, ok := auth.FromContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, msgMissingAuthContext)
	}

	fullPath, err := authz.ExtractPath(req)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, msgInvalidPath)
	}
	tenantID, err := authz.TenantFromPath(fullPath)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, msgTenantScopedPath)
	}
	allowed, err := h.tenantResolver.UserHasTenant(ctx, authCtx.UserID, tenantID)
	if err != nil {
		h.auditor.EmitTaskEvent(ctx, "auth.decision.error", "", correlationIDFromContext(ctx), msgTenantResolutionFailed)
		return nil, status.Error(codes.Internal, msgTenantResolutionFailed)
	}
	if !allowed {
		h.auditor.EmitTaskEvent(ctx, eventAuthDecisionDenied, "", correlationIDFromContext(ctx), msgTenantAccessDenied)
		return nil, tenantMappingDeniedStatus(correlationIDFromContext(ctx), tenantID).Err()
	}
	h.auditor.EmitTaskEvent(ctx, "auth.decision.allowed", "", correlationIDFromContext(ctx), "tenant access allowed")

	correlationID := correlationIDFromContext(ctx)
	// requestedBy is a legacy field. Only verified identity may determine
	// attribution and per-actor limits, including for direct gateway callers.
	requestedBy := authCtx.EffectiveActorID()
	if requestedBy == "" {
		return nil, status.Error(codes.Unauthenticated, msgMissingAuthContext)
	}
	identity := map[string]string{"actor_id": requestedBy, "tenant_id": tenantID}

	parentPath := path.Dir(fullPath)
	if parentPath == "." {
		parentPath = "/"
	}
	folderName := strings.TrimPrefix(fullPath, parentPath+"/")
	if parentPath == "/" {
		folderName = strings.TrimPrefix(fullPath, "/")
	}
	if folderName == "" || strings.Contains(folderName, "/") {
		return nil, status.Error(codes.InvalidArgument, "invalid folder name")
	}

	if !h.allowEnqueue(tenantID, requestedBy) {
		observability.DefaultMetrics.IncRateLimitBlock("enqueue", "tenant_or_actor_rps")
		h.auditor.EmitTaskEvent(ctx, "task.enqueue.throttled", "", correlationID, "enqueue rate limit exceeded", identity)
		return nil, status.Error(codes.ResourceExhausted, "enqueue rate limit exceeded")
	}
	taskID, err := h.queue.EnqueueCreateFolder(ctx, parentPath, folderName, requestedBy, correlationID)
	if err != nil {
		if errors.Is(err, redisq.ErrQueueUnavailable) {
			observability.DefaultMetrics.IncRateLimitBlock("queue", "backpressure")
			h.auditor.EmitTaskEvent(ctx, "task.enqueue.rejected", "", correlationID, "queue unavailable", identity)
			return nil, status.Error(codes.Unavailable, "queue unavailable")
		}
		return nil, err
	}
	h.auditor.EmitTaskEvent(ctx, "task.enqueued", taskID, correlationID, "create_folder queued", identity)
	h.auditor.EmitTaskEvent(ctx, "folder.mutation.requested", taskID, correlationID, "create_folder requested", identity)
	h.log.Event("info", "create folder task queued", map[string]any{
		"event":          "task.queued",
		"request":        "create_folder",
		"actor":          requestedBy,
		"tenant":         tenantID,
		"correlation_id": correlationID,
		"task_id":        taskID,
		"parent":         parentPath,
		"folder":         folderName,
	})
	return &pb.CreateFolderResponse{TaskId: taskID, Status: "queued", Message: "Folder creation scheduled"}, nil
}

func (h *GRPCHandler) InitiateUpload(ctx context.Context, _ *pb.InitiateUploadRequest) (*pb.InitiateUploadResponse, error) {
	if _, ok := auth.FromContext(ctx); !ok {
		return nil, status.Error(codes.Unauthenticated, msgMissingAuthContext)
	}
	return nil, status.Error(codes.Unimplemented, "upload initiation not implemented")
}

func (h *GRPCHandler) CompleteUpload(ctx context.Context, _ *pb.CompleteUploadRequest) (*pb.CompleteUploadResponse, error) {
	if _, ok := auth.FromContext(ctx); !ok {
		return nil, status.Error(codes.Unauthenticated, msgMissingAuthContext)
	}
	return nil, status.Error(codes.Unimplemented, "upload completion not implemented")
}

func (h *GRPCHandler) GetTaskStatus(ctx context.Context, req *pb.TaskStatusRequest) (*pb.TaskStatusResponse, error) {
	authCtx, ok := auth.FromContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, msgMissingAuthContext)
	}

	if req.GetTaskId() == "" {
		return nil, status.Error(codes.NotFound, msgTaskNotFound)
	}

	requestCorrelationID := correlationIDFromContext(ctx)
	taskStatus, err := h.queue.GetStatus(ctx, req.GetTaskId())
	if err != nil {
		if errors.Is(err, redisq.ErrTaskNotFound) {
			return nil, status.Error(codes.NotFound, msgTaskNotFound)
		}
		return nil, status.Error(codes.Internal, "failed to load task status")
	}

	// Use only persisted ownership and current server-side membership. Do not
	// disclose the existence or details of foreign or legacy task records.
	if taskStatus == nil || taskStatus.TaskID != req.GetTaskId() || taskStatus.Status == "" ||
		taskStatus.OwnerUserID == "" || taskStatus.OwnerActorID == "" || taskStatus.TenantID == "" ||
		taskStatus.OwnerUserID != authCtx.UserID || taskStatus.OwnerActorID != authCtx.EffectiveActorID() {
		return nil, status.Error(codes.NotFound, msgTaskNotFound)
	}
	allowed, err := h.tenantResolver.UserHasTenant(ctx, authCtx.UserID, taskStatus.TenantID)
	if err != nil {
		h.auditor.EmitTaskEvent(ctx, "auth.decision.error", "", requestCorrelationID, msgTenantResolutionFailed)
	}
	if err != nil || !allowed {
		return nil, status.Error(codes.NotFound, msgTaskNotFound)
	}

	progress := int32(100)
	if taskStatus.Status == "queued" || taskStatus.Status == "running" {
		progress = 0
	}
	correlationID := taskStatus.CorrelationID
	if correlationID == "" {
		correlationID = requestCorrelationID
	}
	h.log.Event("info", "task status queried", map[string]any{
		"event":          "task.status.read",
		"request":        "get_task_status",
		"correlation_id": correlationID,
		"task_id":        taskStatus.TaskID,
		"status":         taskStatus.Status,
	})

	return &pb.TaskStatusResponse{
		TaskId:   taskStatus.TaskID,
		Status:   taskStatus.Status,
		Message:  taskStatus.Message,
		Progress: progress,
	}, nil
}

func (h *GRPCHandler) GetTask(ctx context.Context, _ *pb.GetTaskRequest) (*pb.GetTaskResponse, error) {
	if _, ok := auth.FromContext(ctx); !ok {
		return nil, status.Error(codes.Unauthenticated, msgMissingAuthContext)
	}
	return nil, status.Error(codes.Unimplemented, "GetTask not implemented")
}

func (h *GRPCHandler) ListObjects(ctx context.Context, req *pb.ListObjectsRequest) (*pb.ListObjectsResponse, error) {
	authCtx, ok := auth.FromContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, msgMissingAuthContext)
	}

	prefix, err := authz.NormalizePath(req.Prefix)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, msgInvalidPath)
	}
	if err := h.ensureTenantAccess(ctx, authCtx, prefix, auth.PermList); err != nil {
		return nil, err
	}
	tenantID, err := authz.TenantFromPath(prefix)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, msgTenantScopedPath)
	}

	items, err := h.objects.List(ctx, prefix)
	if err != nil {
		return nil, err
	}
	out := &pb.ListObjectsResponse{}
	for _, it := range items {
		var modifiedAt *timestamppb.Timestamp
		if !it.ModifiedAt.IsZero() {
			modifiedAt = timestamppb.New(it.ModifiedAt)
		}
		var createdAt *timestamppb.Timestamp
		if !it.CreatedAt.IsZero() {
			createdAt = timestamppb.New(it.CreatedAt)
		}
		out.Items = append(out.Items, &pb.ObjectInfo{
			Path:       it.Path,
			Size:       it.Size,
			IsDir:      it.IsDir,
			ModifiedAt: modifiedAt,
			CreatedAt:  createdAt,
			Owner:      it.Owner,
			Group:      it.Group,
		})
	}
	h.emitReadAudit(ctx, "object.list", tenantID, authCtx, "success", prefix)
	return out, nil
}

func (h *GRPCHandler) UploadObject(ctx context.Context, req *pb.UploadObjectRequest) (*pb.UploadObjectResponse, error) {
	authCtx, ok := auth.FromContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, msgMissingAuthContext)
	}

	normalizedPath, err := authz.NormalizePath(req.Path)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, msgInvalidPath)
	}
	if err := h.ensureTenantAccess(ctx, authCtx, normalizedPath, auth.PermWrite); err != nil {
		return nil, err
	}
	h.auditor.EmitTaskEvent(ctx, "upload.started", "", correlationIDFromContext(ctx), normalizedPath)
	if h.uploads == nil {
		if err := h.objects.Upload(ctx, normalizedPath, req.Content); err != nil {
			return nil, err
		}
	} else {
		idempotencyKey := uploadIdempotencyKey(ctx)
		meta, err := h.uploads.UploadStream(services.WithPublicationActor(ctx, authCtx.EffectiveActorID()), normalizedPath, bytes.NewReader(req.Content), idempotencyKey)
		if err != nil {
			return nil, status.Error(codes.FailedPrecondition, err.Error())
		}
		if meta.CleanupPending {
			h.reportPendingCleanup(ctx, normalizedPath, meta)
			return &pb.UploadObjectResponse{Success: true}, nil
		}
		if meta.Replayed {
			return &pb.UploadObjectResponse{Success: true}, nil
		}
	}
	h.auditor.EmitTaskEvent(ctx, "upload.completed", "", correlationIDFromContext(ctx), normalizedPath)
	return &pb.UploadObjectResponse{Success: true}, nil
}

func uploadIdempotencyKey(ctx context.Context) string {
	values := metadata.ValueFromIncomingContext(ctx, "x-idempotency-key")
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func (h *GRPCHandler) reportPendingCleanup(ctx context.Context, normalizedPath string, meta services.UploadMetadata) {
	// The existing unary response only has a publication success bit.
	if trailerErr := grpc.SetTrailer(ctx, metadata.Pairs("upload-status", services.PublishedCleanupPending, "operation-id", meta.OperationID)); trailerErr != nil && h.log != nil {
		h.log.Warnf("upload retirement trailer unavailable operation_id=%s: %v", meta.OperationID, trailerErr)
	}
	if !meta.Replayed {
		h.auditor.EmitTaskEvent(ctx, "upload.published_cleanup_pending", "", correlationIDFromContext(ctx), normalizedPath, map[string]string{"operation_id": meta.OperationID, "tenant_id": meta.TenantID})
	}
}

// AuditStreamRejection covers decisions made before the generated handler dispatches.
func (h *GRPCHandler) AuditStreamRejection(ctx context.Context, method, target, reason string) {
	if method != "/fileengine.FileEngine/DownloadObject" {
		return
	}
	audit := readaudit.Download{Sink: h.auditor, ID: downloadCorrelationID(ctx), Transport: "grpc", Path: target}
	if reason != "authentication" {
		audit.Actor, _ = auth.FromContext(ctx)
	}
	auditDownloadRejection(ctx, audit, reason)
}

func auditDownloadRejection(ctx context.Context, audit readaudit.Download, reason string) {
	// ACL lookup errors fail closed, but a canceled lookup is not a policy denial.
	if reason == "access" && ctx.Err() != nil {
		audit.Fail(ctx, "canceled")
		return
	}
	audit.Deny(ctx, reason)
}

func downloadCorrelationID(ctx context.Context) string {
	if id := strings.TrimSpace(correlationIDFromContext(ctx)); id != "" {
		return id
	}
	return fallbackCorrelationID()
}

func (h *GRPCHandler) DownloadObject(req *pb.DownloadObjectRequest, stream pb.FileEngine_DownloadObjectServer) error {
	ctx := stream.Context()
	audit := readaudit.Download{Sink: h.auditor, ID: downloadCorrelationID(ctx), Transport: "grpc"}
	authCtx, ok := auth.FromContext(ctx)
	if !ok {
		audit.Deny(ctx, "authentication")
		return status.Error(codes.Unauthenticated, msgMissingAuthContext)
	}
	audit.Actor = authCtx
	objectPath, err := authz.ExtractPath(req)
	if err != nil {
		audit.Deny(ctx, "invalid_path")
		return status.Error(codes.InvalidArgument, "cannot extract path")
	}
	audit.Path = objectPath
	tenantID, err := authz.TenantFromPath(objectPath)
	if err != nil {
		audit.Deny(ctx, "invalid_path")
		return status.Error(codes.InvalidArgument, msgTenantScopedPath)
	}
	// Reuse one generated ID for access decisions and the whole transfer.
	md, _ := metadata.FromIncomingContext(ctx)
	if md == nil {
		md = metadata.MD{}
	}
	md.Set("x-request-id", audit.ID)
	ctx = metadata.NewIncomingContext(ctx, md)
	if err := h.ensureTenantAccess(ctx, authCtx, objectPath, auth.PermRead); err != nil {
		if status.Code(err) == codes.PermissionDenied {
			auditDownloadRejection(ctx, audit, "access")
		} else {
			audit.Fail(ctx, "tenant_resolution")
		}
		return err
	}
	audit.Tenant = tenantID
	audit.Attempt(ctx)
	r, err := h.objects.Open(ctx, objectPath)
	if err != nil {
		audit.Fail(ctx, "open")
		return err
	}
	defer func() { _ = r.Close() }()

	digest, err := sendDownloadChunks(r, stream)
	if err != nil {
		audit.Fail(ctx, "transfer")
		return err
	}
	if h.uploads != nil {
		if err := h.uploads.VerifyIntegrityHash(objectPath, digest); err != nil {
			audit.Fail(ctx, "integrity")
			return status.Error(codes.DataLoss, "integrity validation failed")
		}
	}
	if err := ctx.Err(); err != nil {
		audit.Fail(ctx, "transfer")
		return status.FromContextError(err).Err()
	}
	audit.Complete(ctx)
	return nil
}

func sendDownloadChunks(r io.Reader, stream pb.FileEngine_DownloadObjectServer) (string, error) {
	buf := make([]byte, 64*1024)
	hashr := sha256.New()
	for {
		n, err := r.Read(buf)
		if n > 0 {
			_, _ = hashr.Write(buf[:n])
			if err2 := stream.Send(&pb.DownloadChunk{Data: buf[:n]}); err2 != nil {
				return "", err2
			}
		}
		if err == io.EOF {
			return hex.EncodeToString(hashr.Sum(nil)), nil
		}
		if err != nil {
			return "", err
		}
	}
}

func (h *GRPCHandler) ensureTenantAccess(ctx context.Context, authCtx auth.AuthContext, p string, perm auth.Permission) error {
	tenantID, err := authz.TenantFromPath(p)
	if err != nil {
		return status.Error(codes.InvalidArgument, msgTenantScopedPath)
	}
	allowed, err := h.tenantResolver.UserHasTenant(ctx, authCtx.UserID, tenantID)
	if err != nil {
		h.auditor.EmitTaskEvent(ctx, "auth.decision.error", "", correlationIDFromContext(ctx), msgTenantResolutionFailed)
		observability.DefaultMetrics.ObserveAuthzDecision(false, "tenant_resolver_error")
		return status.Error(codes.Internal, msgTenantResolutionFailed)
	}
	if !allowed {
		h.auditor.EmitTaskEvent(ctx, eventAuthDecisionDenied, "", correlationIDFromContext(ctx), msgTenantAccessDenied)
		observability.DefaultMetrics.ObserveAuthzDecision(false, "tenant_membership")
		return tenantMappingDeniedStatus(correlationIDFromContext(ctx), tenantID).Err()
	}
	if !auth.CanAccess(ctx, authCtx, p, perm, h.acl) {
		h.auditor.EmitTaskEvent(ctx, eventAuthDecisionDenied, "", correlationIDFromContext(ctx), "access denied")
		observability.DefaultMetrics.ObserveAuthzDecision(false, "acl")
		return status.Error(codes.PermissionDenied, "access denied")
	}
	h.auditor.EmitTaskEvent(ctx, "auth.decision.allowed", "", correlationIDFromContext(ctx), "access allowed")
	observability.DefaultMetrics.ObserveAuthzDecision(true, "ok")
	return nil
}

func tenantMappingDeniedStatus(correlationID, tenantID string) *status.Status {
	st := status.New(codes.PermissionDenied, msgTenantAccessDenied)
	withDetails, err := st.WithDetails(&errdetails.ErrorInfo{
		Reason: "tenant_mapping_denied",
		Domain: "file-engine.authz",
		Metadata: map[string]string{
			"tenant_id":      tenantID,
			"correlation_id": correlationID,
			"request_id":     correlationID,
		},
	})
	if err != nil {
		return st
	}
	return withDetails
}

func (h *GRPCHandler) emitReadAudit(ctx context.Context, action, tenantID string, authCtx auth.AuthContext, result, resourcePath string) {
	groups := strings.Join(authCtx.Groups, ",")
	h.auditor.EmitTaskEvent(ctx, action, "", correlationIDFromContext(ctx), resourcePath, map[string]string{
		"tenant_id":       tenantID,
		"actor_id":        authCtx.EffectiveActorID(),
		"actor_subject":   authCtx.UserID,
		"actor_email":     authCtx.Email,
		"actor_groups":    groups,
		"actor_roles":     strings.Join(authCtx.Roles, ","),
		"identity_source": "jwt",
		"action":          action,
		"result":          result,
	})
}

func correlationIDFromContext(ctx context.Context) string {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return fallbackCorrelationID()
	}
	if vals := md.Get("x-request-id"); len(vals) > 0 {
		return vals[0]
	}
	if vals := md.Get("x-correlation-id"); len(vals) > 0 {
		return vals[0]
	}
	return fallbackCorrelationID()
}

func fallbackCorrelationID() string {
	return fmt.Sprintf("corr-%d", time.Now().UTC().UnixNano())
}

func (h *GRPCHandler) allowEnqueue(tenantID, actorID string) bool {
	h.rateMu.Lock()
	defer h.rateMu.Unlock()
	now := time.Now()
	if now.After(h.enqueueReset) {
		h.enqueueByTenant = map[string]int{}
		h.enqueueByActor = map[string]int{}
		h.enqueueReset = now.Add(time.Second)
	}
	h.enqueueByTenant[tenantID]++
	h.enqueueByActor[actorID]++
	return h.enqueueByTenant[tenantID] <= 30 && h.enqueueByActor[actorID] <= 15
}
