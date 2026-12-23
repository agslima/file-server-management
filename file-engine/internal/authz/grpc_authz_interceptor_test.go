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
	mappedInfo := &grpc.StreamServerInfo{FullMethod: "/fileengine.FileEngine/ListObjects"}

	t.Run("rejects unauthenticated mapped stream", func(t *testing.T) {
		ss := &mockServerStream{ctx: context.Background()}
		expectStreamCode(t, interceptor, ss, mappedInfo, func(any, grpc.ServerStream) error {
			t.Fatal("handler should not be called")
			return nil
		}, codes.Unauthenticated)
	})

	t.Run("allows unmapped stream when authenticated", func(t *testing.T) {
		ss := &mockServerStream{ctx: aliceCtx}
		called := false
		err := interceptor(nil, ss, &grpc.StreamServerInfo{FullMethod: "/fileengine.FileEngine/Unmapped"}, func(any, grpc.ServerStream) error {
			called = true
			return nil
		})
		if err != nil || !called {
			t.Fatalf("expected allow for unmapped method, err=%v called=%v", err, called)
		}
	})

	t.Run("denies access after stream cancellation", func(t *testing.T) {
		ctx, cancel := context.WithCancel(aliceCtx)
		cancel()
		ss := &mockServerStream{ctx: ctx, recvMsgs: []any{&pb.ListObjectsRequest{Prefix: "/tenants/acme/projects"}}}
		expectStreamCode(t, interceptor, ss, mappedInfo, func(_ any, stream grpc.ServerStream) error {
			return stream.RecvMsg(&pb.ListObjectsRequest{})
		}, codes.PermissionDenied)
	})

	t.Run("propagates RecvMsg stream error", func(t *testing.T) {
		wantErr := errors.New("stream closed")
		ss := &mockServerStream{ctx: aliceCtx, recvErr: wantErr}
		err := interceptor(nil, ss, mappedInfo, func(_ any, stream grpc.ServerStream) error {
			return stream.RecvMsg(&pb.ListObjectsRequest{})
		})
		if !errors.Is(err, wantErr) {
			t.Fatalf("expected %v, got %v", wantErr, err)
		}
	})

	t.Run("rejects invalid path in RecvMsg with InvalidArgument", func(t *testing.T) {
		ss := &mockServerStream{
			ctx: aliceCtx,
			recvMsgs: []any{
				&pb.ListObjectsRequest{Prefix: "/tenants/acme/../secrets"},
			},
		}
		expectStreamCode(t, interceptor, ss, mappedInfo, func(_ any, stream grpc.ServerStream) error {
			return stream.RecvMsg(&pb.ListObjectsRequest{})
		}, codes.InvalidArgument)
	})

	t.Run("rejects unauthorized first message with PermissionDenied", func(t *testing.T) {
		ss := &mockServerStream{
			ctx: bobCtx,
			recvMsgs: []any{
				&pb.ListObjectsRequest{Prefix: "/tenants/acme/projects"},
			},
		}
		expectStreamCode(t, interceptor, ss, mappedInfo, func(_ any, stream grpc.ServerStream) error {
			return stream.RecvMsg(&pb.ListObjectsRequest{})
		}, codes.PermissionDenied)
	})

	t.Run("allows authorized first message and skips ACL check on subsequent messages", func(t *testing.T) {
		ss := &mockServerStream{
			ctx: aliceCtx,
			recvMsgs: []any{
				&pb.ListObjectsRequest{Prefix: "/tenants/acme/projects"},
				&pb.ListObjectsRequest{Prefix: "/tenants/acme/../ignored-after-first"},
			},
		}
		err := interceptor(nil, ss, mappedInfo, func(_ any, stream grpc.ServerStream) error {
			var req pb.ListObjectsRequest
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
