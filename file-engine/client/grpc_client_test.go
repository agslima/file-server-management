package client

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"

	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

type grpcFixture struct {
	pb.UnimplementedFileEngineServer
}

func (*grpcFixture) CreateFolder(ctx context.Context, req *pb.CreateFolderRequest) (*pb.CreateFolderResponse, error) {
	if req.GetFolderName() == "denied" {
		return nil, status.Error(codes.PermissionDenied, "folder denied")
	}
	if !proto.Equal(req, &pb.CreateFolderRequest{ParentPath: "/tenants/acme", FolderName: "docs", RequestedBy: "alice"}) {
		return nil, status.Error(codes.InvalidArgument, "request fields changed")
	}
	if err := checkRPCContext(ctx); err != nil {
		return nil, err
	}
	return &pb.CreateFolderResponse{TaskId: "task-1", Status: "queued", Message: "accepted"}, nil
}

func (*grpcFixture) GetTaskStatus(ctx context.Context, req *pb.TaskStatusRequest) (*pb.TaskStatusResponse, error) {
	if req.GetTaskId() == "missing" {
		return nil, status.Error(codes.NotFound, "task missing")
	}
	if req.GetTaskId() != "task-1" {
		return nil, status.Error(codes.InvalidArgument, "task ID changed")
	}
	if err := checkRPCContext(ctx); err != nil {
		return nil, err
	}
	return &pb.TaskStatusResponse{TaskId: req.GetTaskId(), Status: "success", Progress: 100, Message: "done"}, nil
}

func checkRPCContext(ctx context.Context) error {
	md, _ := metadata.FromIncomingContext(ctx)
	if values := md.Get("authorization"); len(values) != 1 || values[0] != "Bearer fixture-token" {
		return status.Error(codes.Unauthenticated, "metadata was not forwarded")
	}
	if _, ok := ctx.Deadline(); !ok {
		return status.Error(codes.InvalidArgument, "deadline was not forwarded")
	}
	return nil
}

func newGRPCFixtureClient(t *testing.T) *GRPCClient {
	t.Helper()
	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	pb.RegisterFileEngineServer(server, &grpcFixture{})
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
		if err := <-done; err != nil {
			t.Errorf("gRPC fixture: %v", err)
		}
	})
	c, err := NewGRPCClient("passthrough:///fixture",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func TestGRPCClientConstructorAndClose(t *testing.T) {
	if c, err := NewGRPCClient("fixture"); c != nil || err == nil || !strings.Contains(err.Error(), "missing dial options") {
		t.Fatalf("missing options: client=%v, error=%v", c, err)
	}
	if c, err := NewGRPCClient("fixture", grpc.WithTransportCredentials(nil)); c != nil || err == nil || errors.Unwrap(err) == nil || !strings.HasPrefix(err.Error(), "create grpc client:") {
		t.Fatalf("invalid options: client=%v, error=%v", c, err)
	}
	for _, c := range []*GRPCClient{nil, {}} {
		if err := c.Close(); err != nil {
			t.Fatalf("uninitialized Close: %v", err)
		}
	}
	c, err := NewGRPCClient("passthrough:///fixture", grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if c.conn.GetState() != connectivity.Shutdown {
		t.Fatalf("connection state=%v, want Shutdown", c.conn.GetState())
	}
	if err := c.Close(); status.Code(err) != codes.Canceled {
		t.Fatalf("second Close=%v, want underlying connection error", err)
	}
}

func TestGRPCClientRequestsAndResponses(t *testing.T) {
	c := newGRPCFixtureClient(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer fixture-token")
	folder, err := c.CreateFolder(ctx, &pb.CreateFolderRequest{ParentPath: "/tenants/acme", FolderName: "docs", RequestedBy: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(folder, &pb.CreateFolderResponse{TaskId: "task-1", Status: "queued", Message: "accepted"}) {
		t.Fatalf("folder response=%v", folder)
	}
	task, err := c.GetTaskStatus(ctx, &pb.TaskStatusRequest{TaskId: "task-1"})
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(task, &pb.TaskStatusResponse{TaskId: "task-1", Status: "success", Progress: 100, Message: "done"}) {
		t.Fatalf("task response=%v", task)
	}
}

func TestGRPCClientErrorsAndCancellation(t *testing.T) {
	c := newGRPCFixtureClient(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	folder, err := c.CreateFolder(ctx, &pb.CreateFolderRequest{FolderName: "denied"})
	if folder != nil || status.Code(err) != codes.PermissionDenied || errors.Unwrap(err) == nil || !strings.HasPrefix(err.Error(), "CreateFolder:") {
		t.Fatalf("denied folder=%v, error=%v", folder, err)
	}
	task, err := c.GetTaskStatus(ctx, &pb.TaskStatusRequest{TaskId: "missing"})
	if task != nil || status.Code(err) != codes.NotFound || errors.Unwrap(err) == nil || !strings.HasPrefix(err.Error(), "GetTaskStatus:") {
		t.Fatalf("missing task=%v, error=%v", task, err)
	}
	cancel()
	if folder, err := c.CreateFolder(ctx, &pb.CreateFolderRequest{}); folder != nil || status.Code(err) != codes.Canceled {
		t.Fatalf("canceled folder=%v, error=%v", folder, err)
	}
	if task, err := c.GetTaskStatus(ctx, &pb.TaskStatusRequest{}); task != nil || status.Code(err) != codes.Canceled {
		t.Fatalf("canceled task=%v, error=%v", task, err)
	}
}
