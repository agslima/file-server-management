//go:build integration_authz

package integration

import (
	"bytes"
	"context"
	"io"
	"testing"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/adapters/queue/redisq"
	localstorage "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/authz"
	"github.com/agslima/file-server-management/file-engine/internal/handlers"
	"github.com/agslima/file-server-management/file-engine/internal/services"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type integrationQueueStub struct{}

func (integrationQueueStub) EnqueueCreateFolder(_ context.Context, _, _, _, _ string) (string, error) {
	return "task-integration", nil
}

func (integrationQueueStub) GetStatus(_ context.Context, _ string) (*redisq.TaskStatus, error) {
	return nil, redisq.ErrTaskNotFound
}

type downloadCaptureStream struct {
	grpc.ServerStream
	ctx    context.Context
	chunks [][]byte
}

func (s *downloadCaptureStream) Context() context.Context { return s.ctx }

func (s *downloadCaptureStream) Send(chunk *pb.DownloadChunk) error {
	s.chunks = append(s.chunks, append([]byte(nil), chunk.GetData()...))
	return nil
}

func tenantResolverSeed() auth.TenantResolver {
	return auth.NewInMemoryTenantResolver(map[string][]string{
		"alice": {"acme"},
	})
}

func TestReadListBehaviorAndAuthzRejection(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	storage := localstorage.New(root)
	objectService := services.NewObjectService(storage)
	h := handlers.NewGRPCHandler(integrationQueueStub{}, objectService, nil, auth.NewInMemoryACLStore(), tenantResolverSeed(), nil, nil)

	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"viewer"}})

	if err := storage.CreateFolder(ctx, "/tenants/acme/projects"); err != nil {
		t.Fatalf("create tenant folder: %v", err)
	}
	if err := storage.AtomicWrite(ctx, "/tenants/acme/projects/readme.txt", bytes.NewBufferString("ok")); err != nil {
		t.Fatalf("write tenant file: %v", err)
	}

	start := time.Now().Add(-1 * time.Second)
	resp, err := h.ListObjects(ctx, &pb.ListObjectsRequest{Prefix: "/tenants/acme/projects"})
	if err != nil {
		t.Fatalf("ListObjects for authorized tenant failed: %v", err)
	}
	if len(resp.Items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(resp.Items))
	}
	if resp.Items[0].Path != "/tenants/acme/projects/readme.txt" {
		t.Fatalf("expected file path /tenants/acme/projects/readme.txt, got %q", resp.Items[0].Path)
	}
	if resp.Items[0].IsDir {
		t.Fatalf("expected listed item to be file, got directory")
	}
	if resp.Items[0].ModifiedAt == nil || resp.Items[0].ModifiedAt.AsTime().Before(start) {
		t.Fatalf("expected modified_at after %v, got %+v", start, resp.Items[0].ModifiedAt)
	}
	if resp.Items[0].CreatedAt == nil || resp.Items[0].CreatedAt.AsTime().Before(start) {
		t.Fatalf("expected created_at after %v, got %+v", start, resp.Items[0].CreatedAt)
	}

	cases := []struct {
		name string
		run  func(context.Context) error
	}{
		{
			name: "list unauthorized tenant",
			run: func(ctx context.Context) error {
				_, err := h.ListObjects(ctx, &pb.ListObjectsRequest{Prefix: "/tenants/beta/projects"})
				return err
			},
		},
		{
			name: "read/download unauthorized tenant",
			run: func(ctx context.Context) error {
				stream := &downloadCaptureStream{ctx: ctx}
				return h.DownloadObject(&pb.DownloadObjectRequest{Path: "/tenants/beta/projects/readme.txt"}, stream)
			},
		},
		{
			name: "upload unauthorized tenant",
			run: func(ctx context.Context) error {
				_, err := h.UploadObject(ctx, &pb.UploadObjectRequest{Path: "/tenants/beta/projects/upload.txt", Content: []byte("payload")})
				return err
			},
		},
		{
			name: "create folder unauthorized tenant",
			run: func(ctx context.Context) error {
				_, err := h.CreateFolder(ctx, &pb.CreateFolderRequest{ParentPath: "/tenants/beta/projects", FolderName: "reports"})
				return err
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.run(ctx)
			if status.Code(err) != codes.PermissionDenied {
				t.Fatalf("expected permission denied, got %v", err)
			}
		})
	}
}

func TestCrossTenantPolicyCoverageWithTableDrivenCases(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	storage := localstorage.New(root)
	objectService := services.NewObjectService(storage)
	h := handlers.NewGRPCHandler(integrationQueueStub{}, objectService, nil, auth.NewInMemoryACLStore(), tenantResolverSeed(), nil, nil)

	baseCtx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"admin"}})
	ctx := metadata.NewIncomingContext(baseCtx, metadata.Pairs("x-request-id", "integration-tenant-deny"))

	if err := storage.CreateFolder(ctx, "/tenants/acme/projects"); err != nil {
		t.Fatalf("create authorized tenant folder: %v", err)
	}
	if err := storage.AtomicWrite(ctx, "/tenants/acme/projects/existing.txt", bytes.NewBufferString("ok")); err != nil {
		t.Fatalf("write authorized tenant file: %v", err)
	}

	tests := []struct {
		name         string
		run          func(context.Context) error
		expectDenied bool
	}{
		{
			name: "list authorized tenant",
			run: func(ctx context.Context) error {
				_, err := h.ListObjects(ctx, &pb.ListObjectsRequest{Prefix: "/tenants/acme/projects"})
				return err
			},
			expectDenied: false,
		},
		{
			name: "list unauthorized tenant",
			run: func(ctx context.Context) error {
				_, err := h.ListObjects(ctx, &pb.ListObjectsRequest{Prefix: "/tenants/beta/projects"})
				return err
			},
			expectDenied: true,
		},
		{
			name: "upload authorized tenant",
			run: func(ctx context.Context) error {
				_, err := h.UploadObject(ctx, &pb.UploadObjectRequest{Path: "/tenants/acme/projects/new.txt", Content: []byte("ok")})
				return err
			},
			expectDenied: false,
		},
		{
			name: "upload unauthorized tenant",
			run: func(ctx context.Context) error {
				_, err := h.UploadObject(ctx, &pb.UploadObjectRequest{Path: "/tenants/beta/projects/new.txt", Content: []byte("no")})
				return err
			},
			expectDenied: true,
		},
		{
			name: "create folder authorized tenant",
			run: func(ctx context.Context) error {
				_, err := h.CreateFolder(ctx, &pb.CreateFolderRequest{ParentPath: "/tenants/acme/projects", FolderName: "reports"})
				return err
			},
			expectDenied: false,
		},
		{
			name: "create folder unauthorized tenant",
			run: func(ctx context.Context) error {
				_, err := h.CreateFolder(ctx, &pb.CreateFolderRequest{ParentPath: "/tenants/beta/projects", FolderName: "reports"})
				return err
			},
			expectDenied: true,
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run(ctx)
			if tc.expectDenied {
				if status.Code(err) != codes.PermissionDenied {
					t.Fatalf("expected permission denied, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("expected success, got %v", err)
			}
		})
	}
}

func TestWhitespacePathRejectedBeforeMutation(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	storage := localstorage.New(root)
	objectService := services.NewObjectService(storage)
	h := handlers.NewGRPCHandler(integrationQueueStub{}, objectService, nil, auth.NewInMemoryACLStore(), tenantResolverSeed(), nil, nil)

	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"admin"}})

	// A whitespace segment must be rejected before any protected work
	// (no folder created, no object written, no task enqueued).
	cases := []struct {
		name string
		run  func(context.Context) error
	}{
		{
			name: "list whitespace prefix",
			run: func(ctx context.Context) error {
				_, err := h.ListObjects(ctx, &pb.ListObjectsRequest{Prefix: "/tenants/acme/docs/ /."})
				return err
			},
		},
		{
			name: "upload whitespace path",
			run: func(ctx context.Context) error {
				_, err := h.UploadObject(ctx, &pb.UploadObjectRequest{Path: "/tenants/acme/docs/ /.", Content: []byte("payload")})
				return err
			},
		},
		{
			name: "create folder whitespace path",
			run: func(ctx context.Context) error {
				_, err := h.CreateFolder(ctx, &pb.CreateFolderRequest{ParentPath: "/tenants/acme/docs", FolderName: " /."})
				return err
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run(ctx)
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf("expected invalid argument for whitespace path, got %v", err)
			}
		})
	}
}

func TestEngineBoundaryDeniesCrossTenantEvenWithBuggyUpstreamInputs(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	storage := localstorage.New(root)
	objectService := services.NewObjectService(storage)
	h := handlers.NewGRPCHandler(integrationQueueStub{}, objectService, nil, auth.NewInMemoryACLStore(), tenantResolverSeed(), nil, nil)

	baseCtx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{"admin"}})
	ctx := metadata.NewIncomingContext(baseCtx, metadata.Pairs("x-request-id", "integration-buggy-upstream"))

	if err := storage.CreateFolder(ctx, "/tenants/acme/projects"); err != nil {
		t.Fatalf("create authorized tenant folder: %v", err)
	}
	if err := storage.AtomicWrite(ctx, "/tenants/acme/projects/ok.txt", bytes.NewBufferString("ok")); err != nil {
		t.Fatalf("write authorized tenant file: %v", err)
	}

	// requestedBy below intentionally simulates buggy upstream behavior: it claims a privileged
	// identity different from the authenticated subject. The engine must still deny by auth context
	// user-to-tenant mapping and final in-engine authz checks.
	tests := []struct {
		name string
		run  func(context.Context) error
	}{
		{
			name: "list denied on unauthorized tenant despite upstream context",
			run: func(ctx context.Context) error {
				_, err := h.ListObjects(ctx, &pb.ListObjectsRequest{Prefix: "/tenants/beta/projects"})
				return err
			},
		},
		{
			name: "upload denied on unauthorized tenant despite upstream context",
			run: func(ctx context.Context) error {
				_, err := h.UploadObject(ctx, &pb.UploadObjectRequest{Path: "/tenants/beta/projects/pwned.txt", Content: []byte("no")})
				return err
			},
		},
		{
			name: "folder op denied on unauthorized tenant despite spoofed requestedBy",
			run: func(ctx context.Context) error {
				_, err := h.CreateFolder(ctx, &pb.CreateFolderRequest{
					ParentPath:  "/tenants/beta/projects",
					FolderName:  "finance",
					RequestedBy: "superadmin@upstream.local",
				})
				return err
			},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			err := tc.run(ctx)
			if status.Code(err) != codes.PermissionDenied {
				t.Fatalf("expected permission denied, got %v", err)
			}
		})
	}
}

type downloadOpenSpy struct {
	storage.Storage
	opens int
}

func (s *downloadOpenSpy) Open(ctx context.Context, path string) (io.ReadCloser, error) {
	s.opens++
	return s.Storage.Open(ctx, path)
}

func TestDownloadMembershipBeforeOpen(t *testing.T) {
	ctx := auth.WithAuthContext(t.Context(), auth.AuthContext{UserID: "alice", Roles: []string{"viewer"}})
	acl := auth.NewInMemoryACLStore()
	if err := acl.SetACL(ctx, auth.ACL{
		Path: "/tenants/acme/private", PrincipalID: "user:alice",
		Permissions: map[auth.Permission]bool{auth.PermRead: false},
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		path    string
		tenants auth.TenantResolver
		code    codes.Code
	}{
		{"non-member", "/tenants/beta/report", tenantResolverSeed(), codes.PermissionDenied},
		{"ACL denial", "/tenants/acme/private/report", tenantResolverSeed(), codes.PermissionDenied},
		{"resolver failure", "/tenants/acme/report", auth.NewPostgresTenantResolver(nil), codes.Internal},
		{"missing tenant namespace", "/docs/report", tenantResolverSeed(), codes.InvalidArgument},
		{"authorized download", "/tenants/acme/report", tenantResolverSeed(), codes.OK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &downloadOpenSpy{Storage: localstorage.New(t.TempDir())}
			if tc.code == codes.OK {
				if err := st.AtomicWrite(ctx, tc.path, bytes.NewBufferString("ok")); err != nil {
					t.Fatal(err)
				}
			}
			h := handlers.NewGRPCHandler(integrationQueueStub{}, services.NewObjectService(st), nil, acl, tc.tenants, nil, nil)
			stream := &downloadCaptureStream{ctx: ctx}
			err := h.DownloadObject(&pb.DownloadObjectRequest{Path: tc.path}, stream)
			if status.Code(err) != tc.code {
				t.Fatalf("%s: got %v, want %v", tc.path, err, tc.code)
			}
			if tc.code == codes.OK {
				if st.opens != 1 || string(bytes.Join(stream.chunks, nil)) != "ok" {
					t.Fatalf("%s: expected one open and matching content", tc.path)
				}
			} else if st.opens != 0 || len(stream.chunks) != 0 {
				t.Fatalf("%s: rejected download opened storage or sent data", tc.path)
			}
		})
	}
}

func TestRoutePolicyUnmappedRPCs(t *testing.T) {
	const unknown = "/fileengine.FileEngine/Unclassified"
	store := auth.NewInMemoryACLStore()
	ctx := auth.WithAuthContext(t.Context(), auth.AuthContext{UserID: "alice", Roles: []string{"admin"}})
	req := &pb.ListObjectsRequest{Prefix: "/tenants/acme/docs"}
	if !auth.CanAccess(ctx, auth.AuthContext{UserID: "alice", Roles: []string{"admin"}}, req.Prefix, auth.PermList, store) {
		t.Fatal("fixture requires an otherwise allowed request")
	}
	_, err := authz.GRPCAuthZInterceptor(store)(ctx, req, &grpc.UnaryServerInfo{FullMethod: unknown}, func(context.Context, any) (any, error) {
		t.Fatal("unclassified unary method dispatched")
		return nil, nil
	})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unmapped unary method: %v", err)
	}
	for _, info := range []*grpc.StreamServerInfo{
		{FullMethod: unknown, IsServerStream: true},
		{FullMethod: pb.FileEngine_ListObjects_FullMethodName, IsServerStream: true},
		{FullMethod: pb.FileEngine_DownloadObject_FullMethodName, IsClientStream: true},
	} {
		err := authz.GRPCAuthZStreamInterceptor(store)(nil, &downloadCaptureStream{ctx: ctx}, info, func(any, grpc.ServerStream) error {
			t.Fatal("unclassified or incompatible stream dispatched")
			return nil
		})
		if status.Code(err) != codes.PermissionDenied {
			t.Fatalf("%+v: %v", info, err)
		}
	}
}
