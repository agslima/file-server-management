package authz

import (
	"context"
	"errors"
	"io"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"google.golang.org/protobuf/proto"

	"github.com/agslima/file-server-management/file-engine/internal/auth"
	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

func runListObjectsAuthz(ctx context.Context, req *pb.ListObjectsRequest, store auth.ACLStore) error {
	interceptor := GRPCAuthZInterceptor(store)
	info := &grpc.UnaryServerInfo{FullMethod: "/fileengine.FileEngine/ListObjects"}
	handler := func(_ context.Context, _ any) (any, error) {
		return "ok", nil
	}
	_, err := interceptor(ctx, req, info, handler)
	return err
}

func TestGRPCAuthZInterceptorListObjectsAllowsAuthorized(t *testing.T) {
	store := auth.NewInMemoryACLStore()
	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{
		UserID: "alice",
		Roles:  []string{"viewer"},
	})
	req := &pb.ListObjectsRequest{Prefix: "/tenants/acme/projects"}

	if err := runListObjectsAuthz(ctx, req, store); err != nil {
		t.Fatalf("expected allow, got %v", err)
	}
}

func TestGRPCAuthZInterceptorListObjectsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(auth.WithAuthContext(t.Context(), auth.AuthContext{Roles: []string{"viewer"}}))
	cancel()
	req := &pb.ListObjectsRequest{Prefix: "/tenants/acme/projects"}
	if err := runListObjectsAuthz(ctx, req, auth.NewInMemoryACLStore()); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("canceled lookup should deny access, got %v", err)
	}
}

func TestGRPCAuthZInterceptorListObjectsRejectsUnauthorized(t *testing.T) {
	store := auth.NewInMemoryACLStore()
	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{
		UserID: "bob",
		Roles:  []string{"guest"},
	})
	req := &pb.ListObjectsRequest{Prefix: "/tenants/acme/projects"}

	err := runListObjectsAuthz(ctx, req, store)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected permission denied, got %v", err)
	}
}

func TestGRPCAuthZInterceptorListObjectsRejectsTraversal(t *testing.T) {
	store := auth.NewInMemoryACLStore()
	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{
		UserID: "alice",
		Roles:  []string{"viewer"},
	})
	req := &pb.ListObjectsRequest{Prefix: "/tenants/acme/../secrets"}

	err := runListObjectsAuthz(ctx, req, store)
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected invalid argument, got %v", err)
	}
}

func TestGRPCAuthZInterceptorListObjectsRejectsWhitespaceSegment(t *testing.T) {
	store := auth.NewInMemoryACLStore()
	ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{
		UserID: "alice",
		Roles:  []string{"viewer"},
	})
	req := &pb.ListObjectsRequest{Prefix: "/tenants/acme/docs/ /."}

	err := runListObjectsAuthz(ctx, req, store)
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("expected invalid argument, got %v", err)
	}
}

type mockServerStream struct {
	ctx      context.Context
	recvMsgs []any
	recvErr  error
	idx      int
}

func (m *mockServerStream) SetHeader(metadata.MD) error  { return nil }
func (m *mockServerStream) SendHeader(metadata.MD) error { return nil }
func (m *mockServerStream) SetTrailer(metadata.MD)       {}
func (m *mockServerStream) Context() context.Context     { return m.ctx }
func (m *mockServerStream) SendMsg(any) error            { return nil }
func (m *mockServerStream) RecvMsg(dst any) error {
	if m.recvErr != nil {
		return m.recvErr
	}
	if m.idx >= len(m.recvMsgs) {
		return io.EOF
	}
	switch d := dst.(type) {
	case *pb.DownloadObjectRequest:
		proto.Merge(d, m.recvMsgs[m.idx].(*pb.DownloadObjectRequest))
	case *pb.ListObjectsRequest:
		src := m.recvMsgs[m.idx].(*pb.ListObjectsRequest)
		proto.Merge(d, src)
	case *pb.UploadObjectRequest:
		src := m.recvMsgs[m.idx].(*pb.UploadObjectRequest)
		proto.Merge(d, src)
	}
	m.idx++
	return nil
}

// expectStreamCode runs the stream interceptor against ss and asserts the
// returned error carries the expected status code.
func expectStreamCode(t *testing.T, interceptor grpc.StreamServerInterceptor, ss *mockServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler, want codes.Code) {
	t.Helper()
	err := interceptor(nil, ss, info, handler)
	if status.Code(err) != want {
		t.Fatalf("expected code %v, got %v", want, err)
	}
}

func TestGRPCAuthZStreamInterceptorAndRecvMsg(t *testing.T) {
	store := auth.NewInMemoryACLStore()
	aliceCtx := auth.WithAuthContext(context.Background(), auth.AuthContext{
		UserID: "alice",
		Roles:  []string{"viewer"},
	})
	bobCtx := auth.WithAuthContext(context.Background(), auth.AuthContext{
		UserID: "bob",
		Roles:  []string{"guest"},
	})

	interceptor := GRPCAuthZStreamInterceptor(store)
	mappedInfo := &grpc.StreamServerInfo{FullMethod: pb.FileEngine_DownloadObject_FullMethodName, IsServerStream: true}

	t.Run("rejects unauthenticated mapped stream", func(t *testing.T) {
		ss := &mockServerStream{ctx: context.Background()}
		expectStreamCode(t, interceptor, ss, mappedInfo, func(any, grpc.ServerStream) error {
			t.Fatal("handler should not be called")
			return nil
		}, codes.Unauthenticated)
	})

	t.Run("denies unmapped stream when authenticated", func(t *testing.T) {
		ss := &mockServerStream{ctx: aliceCtx}
		called := false
		err := interceptor(nil, ss, &grpc.StreamServerInfo{FullMethod: "/fileengine.FileEngine/Unmapped"}, func(any, grpc.ServerStream) error {
			called = true
			return nil
		})
		if status.Code(err) != codes.PermissionDenied || called {
			t.Fatalf("expected denial for unmapped method, err=%v called=%v", err, called)
		}
	})

	t.Run("denies access after stream cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(aliceCtx)
		cancel()
		ss := &mockServerStream{ctx: ctx, recvMsgs: []any{&pb.DownloadObjectRequest{Path: "/tenants/acme/projects"}}}
		expectStreamCode(t, interceptor, ss, mappedInfo, func(_ any, stream grpc.ServerStream) error {
			return stream.RecvMsg(&pb.DownloadObjectRequest{})
		}, codes.PermissionDenied)
	})

	t.Run("propagates RecvMsg stream error", func(t *testing.T) {
		wantErr := errors.New("stream closed")
		ss := &mockServerStream{ctx: aliceCtx, recvErr: wantErr}
		err := interceptor(nil, ss, mappedInfo, func(_ any, stream grpc.ServerStream) error {
			return stream.RecvMsg(&pb.DownloadObjectRequest{})
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("expected %v, got %v", wantErr, err)
		}
	})

	t.Run("rejects invalid path in RecvMsg with InvalidArgument", func(t *testing.T) {
		ss := &mockServerStream{
			ctx: aliceCtx,
			recvMsgs: []any{
				&pb.DownloadObjectRequest{Path: "/tenants/acme/../secrets"},
			},
		}
		expectStreamCode(t, interceptor, ss, mappedInfo, func(_ any, stream grpc.ServerStream) error {
			return stream.RecvMsg(&pb.DownloadObjectRequest{})
		}, codes.InvalidArgument)
	})

	t.Run("rejects unauthorized first message with PermissionDenied", func(t *testing.T) {
		ss := &mockServerStream{
			ctx: bobCtx,
			recvMsgs: []any{
				&pb.DownloadObjectRequest{Path: "/tenants/acme/projects"},
			},
		}
		expectStreamCode(t, interceptor, ss, mappedInfo, func(_ any, stream grpc.ServerStream) error {
			return stream.RecvMsg(&pb.DownloadObjectRequest{})
		}, codes.PermissionDenied)
	})

	t.Run("allows authorized first message and skips ACL check on subsequent messages", func(t *testing.T) {
		ss := &mockServerStream{
			ctx: aliceCtx,
			recvMsgs: []any{
				&pb.DownloadObjectRequest{Path: "/tenants/acme/projects"},
				&pb.DownloadObjectRequest{Path: "/tenants/acme/../ignored-after-first"},
			},
		}
		err := interceptor(nil, ss, mappedInfo, func(_ any, stream grpc.ServerStream) error {
			var req pb.DownloadObjectRequest
			if err := stream.RecvMsg(&req); err != nil {
				return err
			}
			return stream.RecvMsg(&req)
		})
		if err != nil {
			t.Fatalf("expected allow, got %v", err)
		}
	})
}

func TestGRPCAuthZRequiresIdentityBeforeDispatch(t *testing.T) {
	store := auth.NewInMemoryACLStore()
	const unmapped = "/fileengine.FileEngine/Unmapped"
	for _, tc := range []struct {
		method   string
		signedIn bool
		want     codes.Code
	}{
		{unmapped, false, codes.Unauthenticated},
		{unmapped, true, codes.PermissionDenied},
		{pb.FileEngine_DownloadObject_FullMethodName, true, codes.PermissionDenied},
		{pb.FileEngine_ListObjects_FullMethodName, false, codes.Unauthenticated},
	} {
		ctx := t.Context()
		if tc.signedIn {
			ctx = auth.WithAuthContext(ctx, auth.AuthContext{UserID: "alice"})
		}
		called := false
		_, err := GRPCAuthZInterceptor(store)(ctx, nil, &grpc.UnaryServerInfo{FullMethod: tc.method}, func(context.Context, any) (any, error) {
			called = true
			return nil, nil
		})
		if status.Code(err) != tc.want || called {
			t.Fatalf("%s: error %v, dispatched %t", tc.method, err, called)
		}
	}
	expectStreamCode(t, GRPCAuthZStreamInterceptor(store), &mockServerStream{ctx: t.Context()}, &grpc.StreamServerInfo{FullMethod: unmapped}, func(any, grpc.ServerStream) error {
		t.Fatal("anonymous stream dispatched")
		return nil
	}, codes.Unauthenticated)
}

type rejectionRecorder struct {
	calls                      int
	method, path, reason, user string
}

func (r *rejectionRecorder) AuditStreamRejection(ctx context.Context, method, path, reason string) {
	r.calls++
	r.method, r.path, r.reason = method, path, reason
	actor, _ := auth.FromContext(ctx)
	r.user = actor.UserID
}

func TestDownloadStreamRejectionAudit(t *testing.T) {
	ctx := auth.WithAuthContext(t.Context(), auth.AuthContext{UserID: "alice", Roles: []string{"guest"}})
	info := &grpc.StreamServerInfo{FullMethod: pb.FileEngine_DownloadObject_FullMethodName, IsServerStream: true}
	for _, tc := range []struct {
		path, target, reason string
		code                 codes.Code
	}{
		{"/tenants/acme/../secret", "", "invalid_path", codes.InvalidArgument},
		{"/tenants/acme//report", "/tenants/acme/report", "access", codes.PermissionDenied},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			rec := &rejectionRecorder{}
			ss := &mockServerStream{ctx: ctx, recvMsgs: []any{&pb.DownloadObjectRequest{Path: tc.path}}}
			err := GRPCAuthZStreamInterceptor(auth.NewInMemoryACLStore())(rec, ss, info, func(_ any, stream grpc.ServerStream) error {
				return stream.RecvMsg(&pb.DownloadObjectRequest{})
			})
			want := rejectionRecorder{1, info.FullMethod, tc.target, tc.reason, "alice"}
			if status.Code(err) != tc.code || *rec != want {
				t.Fatalf("got %v and %+v, want %v and %+v", err, *rec, tc.code, want)
			}
		})
	}
}
