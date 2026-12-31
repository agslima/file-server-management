package handlers

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/agslima/file-server-management/file-engine/internal/adapters/queue/redisq"
	adaptersecurity "github.com/agslima/file-server-management/file-engine/internal/adapters/security"
	localstorage "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/authz"
	"github.com/agslima/file-server-management/file-engine/internal/services"
	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

type fakeTaskQueue struct {
	enqueued   *enqueueRecord
	statuses   map[string]*redisq.TaskStatus
	enqueueErr error
}

type mutableTenantResolver struct {
	allowed bool
}

func (m *mutableTenantResolver) ResolveTenants(_ context.Context, _ string) ([]string, error) {
	if m.allowed {
		return []string{"acme"}, nil
	}
	return nil, nil
}

func (m *mutableTenantResolver) UserHasTenant(_ context.Context, _, tenantID string) (bool, error) {
	return m.allowed && tenantID == "acme", nil
}

type enqueueRecord struct {
	parentPath    string
	folderName    string
	requestedBy   string
	correlationID string
}

func (q *fakeTaskQueue) EnqueueCreateFolder(_ context.Context, parentPath, folderName, requestedBy, correlationID string) (string, error) {
	if q.enqueueErr != nil {
		return "", q.enqueueErr
	}
	q.enqueued = &enqueueRecord{parentPath: parentPath, folderName: folderName, requestedBy: requestedBy, correlationID: correlationID}
	id := "task-abc"
	if q.statuses == nil {
		q.statuses = map[string]*redisq.TaskStatus{}
	}
	q.statuses[id] = &redisq.TaskStatus{TaskID: id, Status: "queued", CorrelationID: correlationID, Message: "task accepted"}
	return id, nil
}

func (q *fakeTaskQueue) GetStatus(_ context.Context, id string) (*redisq.TaskStatus, error) {
	if q.statuses == nil {
		return nil, redisq.ErrTaskNotFound
	}
	st, ok := q.statuses[id]
	if !ok {
		return nil, redisq.ErrTaskNotFound
	}
	return st, nil
}

func tenantResolverForTests() auth.TenantResolver {
	return auth.NewInMemoryTenantResolver(map[string][]string{
		"alice": {"acme"},
	})
}

func TestCreateFolderRequiresAuthContext(t *testing.T) {
	h := NewGRPCHandler(&fakeTaskQueue{}, nil, nil, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, nil)

	_, err := h.CreateFolder(context.Background(), &pb.CreateFolderRequest{ParentPath: "/tenants/acme", FolderName: "reports"})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected unauthenticated, got %v", err)
	}
}

func TestCreateFolderRejectsNonTenantPath(t *testing.T) {
	h := NewGRPCHandler(&fakeTaskQueue{}, nil, nil, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, nil)
	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"admin"}})

	_, err := h.CreateFolder(ctx, &pb.CreateFolderRequest{ParentPath: "/projects/shared", FolderName: "reports"})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected invalid argument for non-tenant path, got %v", err)
	}
}

func TestCreateFolderRejectsUnauthorizedTenant(t *testing.T) {
	h := NewGRPCHandler(&fakeTaskQueue{}, nil, nil, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, nil)
	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"admin"}})

	_, err := h.CreateFolder(ctx, &pb.CreateFolderRequest{ParentPath: "/tenants/beta", FolderName: "reports"})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected permission denied for tenant mismatch, got %v", err)
	}
}

func TestCreateFolderEnqueuesWithCorrelationAndActorFallback(t *testing.T) {
	q := &fakeTaskQueue{}
	h := NewGRPCHandler(q, nil, nil, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, nil)

	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"admin"}})
	ctx = metadata.NewIncomingContext(ctx, metadata.Pairs("x-request-id", "req-123"))

	resp, err := h.CreateFolder(ctx, &pb.CreateFolderRequest{ParentPath: "/tenants/acme", FolderName: "reports"})
	if err != nil {
		t.Fatalf("CreateFolder returned error: %v", err)
	}
	if resp.TaskId == "" || resp.Status != "queued" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if q.enqueued == nil {
		t.Fatalf("expected queue enqueue to be called")
	}
	if q.enqueued.requestedBy != "alice" {
		t.Fatalf("expected requestedBy fallback to auth subject, got %q", q.enqueued.requestedBy)
	}
	if q.enqueued.correlationID != "req-123" {
		t.Fatalf("expected correlation id propagated, got %q", q.enqueued.correlationID)
	}
}

func TestGetTaskStatusRequiresAuthAndReturnsPersistedStatus(t *testing.T) {
	q := &fakeTaskQueue{statuses: map[string]*redisq.TaskStatus{"task-abc": {TaskID: "task-abc", Status: "success", Message: "done", OwnerUserID: "alice", OwnerActorID: "alice", TenantID: "acme"}}}
	h := NewGRPCHandler(q, nil, nil, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, nil)

	_, err := h.GetTaskStatus(context.Background(), &pb.TaskStatusRequest{TaskId: "task-abc"})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected unauthenticated, got %v", err)
	}

	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"viewer"}})
	resp, err := h.GetTaskStatus(ctx, &pb.TaskStatusRequest{TaskId: "task-abc"})
	if err != nil {
		t.Fatalf("GetTaskStatus returned error: %v", err)
	}
	if resp.Status != "success" || resp.Message != "done" || resp.Progress != 100 {
		t.Fatalf("unexpected task status response: %+v", resp)
	}
}

func TestCreateFolderEnqueuesNormalizedPath(t *testing.T) {
	q := &fakeTaskQueue{}
	h := NewGRPCHandler(q, nil, nil, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, nil)

	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"admin"}})
	_, err := h.CreateFolder(ctx, &pb.CreateFolderRequest{ParentPath: `tenants\acme\projects//`, FolderName: "reports"})
	if err != nil {
		t.Fatalf("CreateFolder returned error: %v", err)
	}
	if q.enqueued == nil {
		t.Fatalf("expected queue enqueue to be called")
	}
	if q.enqueued.parentPath != "/tenants/acme/projects" {
		t.Fatalf("expected normalized parent path, got %q", q.enqueued.parentPath)
	}
	if q.enqueued.folderName != "reports" {
		t.Fatalf("expected folder name reports, got %q", q.enqueued.folderName)
	}
}

func TestCreateFolderWithNilResolverDefaultsToDenyAll(t *testing.T) {
	h := NewGRPCHandler(&fakeTaskQueue{}, nil, nil, auth.NewInMemoryACLStore(), nil, nil, nil)
	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"admin"}})

	_, err := h.CreateFolder(ctx, &pb.CreateFolderRequest{ParentPath: "/tenants/acme", FolderName: "reports"})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected permission denied for deny-all default, got %v", err)
	}
}

func TestListObjectsReturnsEntries(t *testing.T) {
	root := t.TempDir()
	st := localstorage.New(root)
	obj := services.NewObjectService(st)
	h := NewGRPCHandler(&fakeTaskQueue{}, obj, nil, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, nil)

	start := time.Now().Add(-time.Second)
	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"viewer"}})
	if err := st.CreateFolder(ctx, "/tenants/acme/projects"); err != nil {
		t.Fatalf("create folder: %v", err)
	}
	if err := st.AtomicWrite(ctx, "/tenants/acme/projects/report.txt", bytes.NewBufferString("ok")); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if err := st.CreateFolder(ctx, "/tenants/acme/projects/reports"); err != nil {
		t.Fatalf("create subdir: %v", err)
	}

	resp, err := h.ListObjects(ctx, &pb.ListObjectsRequest{Prefix: `tenants\acme\projects//`})
	if err != nil {
		t.Fatalf("ListObjects returned error: %v", err)
	}
	if len(resp.Items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(resp.Items))
	}
	seen := map[string]*pb.ObjectInfo{}
	for _, it := range resp.Items {
		seen[it.Path] = it
	}
	file := seen["/tenants/acme/projects/report.txt"]
	if file == nil || file.IsDir {
		t.Fatalf("expected file /tenants/acme/projects/report.txt, got %+v", resp.Items)
	}
	if file.Size != 2 {
		t.Fatalf("expected size 2 for /tenants/acme/projects/report.txt, got %d", file.Size)
	}
	if file.ModifiedAt == nil || file.ModifiedAt.AsTime().Before(start) {
		t.Fatalf("expected modified_at after %v, got %+v", start, file.ModifiedAt)
	}
	if file.CreatedAt == nil || file.CreatedAt.AsTime().Before(start) {
		t.Fatalf("expected created_at after %v, got %+v", start, file.CreatedAt)
	}
	if file.Owner != strconv.Itoa(os.Getuid()) {
		t.Fatalf("expected owner %d, got %q", os.Getuid(), file.Owner)
	}
	if file.Group != strconv.Itoa(os.Getgid()) {
		t.Fatalf("expected group %d, got %q", os.Getgid(), file.Group)
	}
	dir := seen["/tenants/acme/projects/reports"]
	if dir == nil || !dir.IsDir {
		t.Fatalf("expected dir /tenants/acme/projects/reports, got %+v", resp.Items)
	}
}

func TestListObjectsRequiresAuthContext(t *testing.T) {
	root := t.TempDir()
	st := localstorage.New(root)
	obj := services.NewObjectService(st)
	h := NewGRPCHandler(&fakeTaskQueue{}, obj, nil, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, nil)

	_, err := h.ListObjects(context.Background(), &pb.ListObjectsRequest{Prefix: "/tenants/acme/projects"})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected unauthenticated, got %v", err)
	}
}

func TestListObjectsRejectsUnauthorizedTenant(t *testing.T) {
	root := t.TempDir()
	st := localstorage.New(root)
	obj := services.NewObjectService(st)
	h := NewGRPCHandler(&fakeTaskQueue{}, obj, nil, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, nil)

	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"viewer"}})
	_, err := h.ListObjects(ctx, &pb.ListObjectsRequest{Prefix: "/tenants/beta/projects"})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected permission denied, got %v", err)
	}
}

type fakeDownloadStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (f *fakeDownloadStream) Context() context.Context { return f.ctx }
func (f *fakeDownloadStream) Send(*pb.DownloadChunk) error {
	return nil
}

func TestDownloadObjectRejectsUnauthorizedTenant(t *testing.T) {
	root := t.TempDir()
	st := localstorage.New(root)
	obj := services.NewObjectService(st)
	h := NewGRPCHandler(&fakeTaskQueue{}, obj, nil, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, nil)

	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"viewer"}})
	stream := &fakeDownloadStream{ctx: ctx}
	err := h.DownloadObject(&pb.DownloadObjectRequest{Path: "/tenants/beta/projects/report.txt"}, stream)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected permission denied, got %v", err)
	}
}

func TestUploadObjectRequiresAuthContext(t *testing.T) {
	root := t.TempDir()
	st := localstorage.New(root)
	obj := services.NewObjectService(st)
	h := NewGRPCHandler(&fakeTaskQueue{}, obj, nil, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, nil)

	_, err := h.UploadObject(context.Background(), &pb.UploadObjectRequest{Path: "/tenants/acme/projects/new.txt", Content: []byte("ok")})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected unauthenticated, got %v", err)
	}
}

func TestUploadObjectRejectsUnauthorizedTenant(t *testing.T) {
	root := t.TempDir()
	st := localstorage.New(root)
	obj := services.NewObjectService(st)
	h := NewGRPCHandler(&fakeTaskQueue{}, obj, nil, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, nil)

	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"admin"}})
	_, err := h.UploadObject(ctx, &pb.UploadObjectRequest{Path: "/tenants/beta/projects/new.txt", Content: []byte("ok")})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected permission denied, got %v", err)
	}
}

func TestMembershipRevocationBlocksAccessImmediately(t *testing.T) {
	root := t.TempDir()
	st := localstorage.New(root)
	obj := services.NewObjectService(st)
	resolver := &mutableTenantResolver{allowed: true}
	h := NewGRPCHandler(&fakeTaskQueue{}, obj, nil, auth.NewInMemoryACLStore(), resolver, nil, nil)
	if err := st.CreateFolder(context.Background(), "/tenants/acme"); err != nil {
		t.Fatalf("seed tenant dir: %v", err)
	}

	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"admin"}})
	if _, err := h.ListObjects(ctx, &pb.ListObjectsRequest{Prefix: "/tenants/acme"}); err != nil {
		t.Fatalf("expected access before revoke, got %v", err)
	}

	resolver.allowed = false
	_, err := h.ListObjects(ctx, &pb.ListObjectsRequest{Prefix: "/tenants/acme"})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected permission denied after revoke, got %v", err)
	}
}

type auditSpyEvent struct {
	event         string
	taskID        string
	correlationID string
	message       string
}

type auditSpy struct {
	events []auditSpyEvent
}

func (a *auditSpy) EmitTaskEvent(_ context.Context, event, taskID, correlationID, message string, _ ...map[string]string) {
	a.events = append(a.events, auditSpyEvent{event: event, taskID: taskID, correlationID: correlationID, message: message})
}

func TestCreateFolderEmitsAuditForAuthDecisionAndEnqueue(t *testing.T) {
	q := &fakeTaskQueue{}
	auditor := &auditSpy{}
	h := NewGRPCHandler(q, nil, nil, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, auditor)

	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"admin"}})
	ctx = metadata.NewIncomingContext(ctx, metadata.Pairs("x-request-id", "req-audit-1"))

	_, err := h.CreateFolder(ctx, &pb.CreateFolderRequest{ParentPath: "/tenants/acme", FolderName: "reports"})
	if err != nil {
		t.Fatalf("CreateFolder returned error: %v", err)
	}

	if len(auditor.events) < 3 {
		t.Fatalf("expected at least 3 audit events, got %+v", auditor.events)
	}
	if auditor.events[0].event != "auth.decision.allowed" {
		t.Fatalf("expected first event auth.decision.allowed, got %+v", auditor.events[0])
	}
	if auditor.events[1].event != "task.enqueued" {
		t.Fatalf("expected second event task.enqueued, got %+v", auditor.events[1])
	}
	if auditor.events[2].event != "folder.mutation.requested" {
		t.Fatalf("expected third event folder.mutation.requested, got %+v", auditor.events[2])
	}
}

func TestUploadObjectEmitsAuditStartAndFinish(t *testing.T) {
	root := t.TempDir()
	st := localstorage.New(root)
	obj := services.NewObjectService(st)
	auditor := &auditSpy{}
	h := NewGRPCHandler(&fakeTaskQueue{}, obj, nil, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, auditor)

	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"admin"}})
	ctx = metadata.NewIncomingContext(ctx, metadata.Pairs("x-request-id", "req-upload-audit"))

	_, err := h.UploadObject(ctx, &pb.UploadObjectRequest{Path: "/tenants/acme/projects/a.txt", Content: []byte("ok")})
	if err != nil {
		t.Fatalf("UploadObject returned error: %v", err)
	}

	seenStart := false
	seenFinish := false
	for _, ev := range auditor.events {
		if ev.event == "upload.started" {
			seenStart = true
		}
		if ev.event == "upload.completed" {
			seenFinish = true
		}
	}
	if !seenStart || !seenFinish {
		t.Fatalf("expected upload.started and upload.completed events, got %+v", auditor.events)
	}
}

func TestCreateFolderQueueUnavailableReturnsUnavailable(t *testing.T) {
	q := &fakeTaskQueue{enqueueErr: redisq.ErrQueueUnavailable}
	h := NewGRPCHandler(q, nil, nil, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, nil)
	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"admin"}})
	_, err := h.CreateFolder(ctx, &pb.CreateFolderRequest{ParentPath: "/tenants/acme", FolderName: "reports"})
	if status.Code(err) != codes.Unavailable {
		t.Fatalf("expected unavailable, got %v", err)
	}
}

type cancelDownloadStream struct {
	*fakeDownloadStream
	cancel context.CancelFunc
}

func (s *cancelDownloadStream) Send(*pb.DownloadChunk) error {
	s.cancel()
	return nil
}

func TestDownloadAuditLateFailure(t *testing.T) {
	const target = "/tenants/acme/projects/report.txt"
	for _, tc := range []struct {
		reason string
		code   codes.Code
	}{
		{"integrity", codes.DataLoss},
		{"transfer", codes.Canceled},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			st := localstorage.New(t.TempDir())
			uploads := services.NewUploadService(st, adaptersecurity.NewMalwareScannerStub(), services.UploadPolicy{
				RequireCleanScan: true, MaxObjectSizeBytes: 4096, TenantQuotaBytes: 1 << 20,
			})
			if _, err := uploads.Upload(t.Context(), target, []byte("original")); err != nil {
				t.Fatal(err)
			}
			auditor := &auditSpy{}
			h := NewGRPCHandler(&fakeTaskQueue{}, services.NewObjectService(st), uploads, auth.NewInMemoryACLStore(), tenantResolverForTests(), nil, auditor)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx = auth.WithAuthContext(ctx, auth.AuthContext{UserID: "alice", Roles: []string{"viewer"}})
			base := &fakeDownloadStream{ctx: ctx}
			var stream pb.FileEngine_DownloadObjectServer = base
			if tc.code == codes.Canceled {
				stream = &cancelDownloadStream{base, cancel}
			} else if err := st.AtomicWrite(ctx, target, bytes.NewBufferString("changed")); err != nil {
				t.Fatal(err)
			}
			err := h.DownloadObject(&pb.DownloadObjectRequest{Path: target}, stream)
			if status.Code(err) != tc.code {
				t.Fatalf("expected %v, got %v", tc.code, err)
			}
			events := auditor.events
			if len(events) != 3 || events[0].event != "auth.decision.allowed" ||
				events[1].event != "object.read" || events[2].event != "object.download.failed" ||
				events[2].message != tc.reason || events[0].correlationID == "" ||
				events[0].correlationID != events[1].correlationID || events[1].correlationID != events[2].correlationID {
				t.Fatalf("expected correlated authorization, attempt and failure: %+v", events)
			}
		})
	}
}

type cancelDownloadACL struct {
	auth.ACLStore
	cancel context.CancelFunc
}

func (s cancelDownloadACL) GetACLs(ctx context.Context, _ string) ([]auth.ACL, error) {
	s.cancel()
	return nil, ctx.Err()
}

type downloadRequestStream struct{ *fakeDownloadStream }

func (s downloadRequestStream) RecvMsg(m any) error {
	m.(*pb.DownloadObjectRequest).Path = "/tenants/acme/report"
	return nil
}

func TestDownloadAuditCanceledAccess(t *testing.T) {
	for _, stage := range []string{"interceptor", "handler"} {
		t.Run(stage, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx = auth.WithAuthContext(ctx, auth.AuthContext{UserID: "alice", Roles: []string{"viewer"}})
			md := metadata.Pairs("x-correlation-id", "audit-cancel")
			ctx = metadata.NewIncomingContext(ctx, md)
			stream := downloadRequestStream{&fakeDownloadStream{ctx: ctx}}
			acl := cancelDownloadACL{cancel: cancel}
			auditor := &auditSpy{}
			h := NewGRPCHandler(&fakeTaskQueue{}, nil, nil, acl, tenantResolverForTests(), nil, auditor)
			req := &pb.DownloadObjectRequest{Path: "/tenants/acme/report"}
			var err error
			if stage == "interceptor" {
				info := &grpc.StreamServerInfo{FullMethod: pb.FileEngine_DownloadObject_FullMethodName, IsServerStream: true}
				err = authz.GRPCAuthZStreamInterceptor(acl)(h, stream, info, func(_ any, ss grpc.ServerStream) error {
					return ss.RecvMsg(req)
				})
			} else {
				err = h.DownloadObject(req, stream)
			}
			if status.Code(err) != codes.PermissionDenied || ctx.Err() != context.Canceled {
				t.Fatalf("expected permission denied after cancellation, got %v (context %v)", err, ctx.Err())
			}
			if len(md.Get("x-request-id")) != 0 {
				t.Fatal("download modified incoming metadata")
			}
			var downloads []auditSpyEvent
			for _, event := range auditor.events {
				if event.event != eventAuthDecisionDenied {
					downloads = append(downloads, event)
				}
			}
			if len(downloads) != 1 || downloads[0].event != "object.download.failed" || downloads[0].message != "canceled" || downloads[0].correlationID != "audit-cancel" {
				t.Fatalf("expected one correlated failure, got %+v", auditor.events)
			}
		})
	}
}

func TestCreateFolderVerifiedActorRateLimit(t *testing.T) {
	q := &fakeTaskQueue{}
	resolver := auth.NewInMemoryTenantResolver(map[string][]string{"alice": {"acme"}, "bob": {"acme"}})
	h := NewGRPCHandler(q, nil, nil, auth.NewInMemoryACLStore(), resolver, nil, nil)
	h.enqueueReset = time.Now().Add(time.Hour)
	for i := range 16 {
		ctx := auth.WithAuthContext(t.Context(), auth.AuthContext{UserID: "alice", ActorID: "verified-alice"})
		_, err := h.CreateFolder(ctx, &pb.CreateFolderRequest{ParentPath: "/tenants/acme", FolderName: "reports", RequestedBy: strconv.Itoa(i)})
		if i == 15 {
			if status.Code(err) != codes.ResourceExhausted {
				t.Fatal(err)
			}
		} else if err != nil || q.enqueued.requestedBy != "verified-alice" {
			t.Fatal(err, q.enqueued)
		}
	}
	ctx := auth.WithAuthContext(t.Context(), auth.AuthContext{UserID: "bob", ActorID: "verified-bob"})
	if _, err := h.CreateFolder(ctx, &pb.CreateFolderRequest{ParentPath: "/tenants/acme", FolderName: "reports", RequestedBy: "verified-alice"}); err != nil || q.enqueued.requestedBy != "verified-bob" {
		t.Fatal(err, q.enqueued)
	}
}

type taskStatusFailingResolver struct {
	auth.TenantResolver
}

func (taskStatusFailingResolver) UserHasTenant(context.Context, string, string) (bool, error) {
	return false, errors.New("membership unavailable")
}

func TestTaskStatusOwnership(t *testing.T) {
	const id = "task-abc"
	owned := redisq.TaskStatus{TaskID: id, Status: "failed", Message: "private error", OwnerUserID: "alice", OwnerActorID: "actor", TenantID: "acme"}
	members := auth.NewInMemoryTenantResolver(map[string][]string{
		"alice": {"acme"},
		"bob":   {"acme"},
		"eve":   {"beta"},
	})
	for _, tc := range []struct {
		name     string
		user     string
		actor    string
		task     *redisq.TaskStatus
		resolver auth.TenantResolver
		want     codes.Code
	}{
		{"owner", "alice", "actor", &owned, members, codes.OK},
		{"tenant-peer-same-actor", "bob", "actor", &owned, members, codes.NotFound},
		{"foreign-tenant", "eve", "actor", &owned, members, codes.NotFound},
		{"changed-actor", "alice", "other", &owned, members, codes.NotFound},
		{"revoked-owner", "alice", "actor", &owned, auth.NewDenyAllTenantResolver(), codes.NotFound},
		{"resolver-failure", "alice", "actor", &owned, taskStatusFailingResolver{}, codes.NotFound},
		{"legacy", "alice", "actor", &redisq.TaskStatus{TaskID: id, Status: "success"}, members, codes.NotFound},
		{"missing-tenant", "alice", "actor", &redisq.TaskStatus{TaskID: id, Status: "queued", OwnerUserID: "alice", OwnerActorID: "actor"}, members, codes.NotFound},
		{"missing-subject", "alice", "actor", &redisq.TaskStatus{TaskID: id, Status: "queued", OwnerActorID: "actor", TenantID: "acme"}, members, codes.NotFound},
		{"missing-actor", "alice", "actor", &redisq.TaskStatus{TaskID: id, Status: "queued", OwnerUserID: "alice", TenantID: "acme"}, members, codes.NotFound},
		{"mismatched-id", "alice", "actor", &redisq.TaskStatus{TaskID: "other", Status: "queued", OwnerUserID: "alice", OwnerActorID: "actor", TenantID: "acme"}, members, codes.NotFound},
		{"missing-status", "alice", "actor", &redisq.TaskStatus{TaskID: id, OwnerUserID: "alice", OwnerActorID: "actor", TenantID: "acme"}, members, codes.NotFound},
		{"unknown", "alice", "actor", nil, members, codes.NotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := &fakeTaskQueue{statuses: map[string]*redisq.TaskStatus{}}
			if tc.task != nil {
				q.statuses[id] = tc.task
			}
			h := NewGRPCHandler(q, nil, nil, auth.NewInMemoryACLStore(), tc.resolver, nil, nil)
			ctx := auth.WithAuthContext(t.Context(), auth.AuthContext{UserID: tc.user, ActorID: tc.actor, Roles: []string{"admin"}})
			resp, err := h.GetTaskStatus(ctx, &pb.TaskStatusRequest{TaskId: id})
			if status.Code(err) != tc.want {
				t.Fatalf("status = %v, want %v", err, tc.want)
			}
			if tc.want == codes.OK {
				if resp.GetTaskId() != id || resp.GetStatus() != "failed" || resp.GetMessage() != "private error" {
					t.Fatalf("unexpected owner response: %+v", resp)
				}
			} else if resp != nil || status.Convert(err).Message() != msgTaskNotFound {
				t.Fatalf("denial disclosed task information: %+v, %v", resp, err)
			}
		})
	}
}
