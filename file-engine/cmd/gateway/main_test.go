package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

type gatewayBackend struct {
	pb.UnimplementedFileEngineServer
}

func (*gatewayBackend) CreateFolder(_ context.Context, req *pb.CreateFolderRequest) (*pb.CreateFolderResponse, error) {
	if req.GetFolderName() != "docs" {
		return nil, status.Error(codes.InvalidArgument, "unexpected folder")
	}
	return &pb.CreateFolderResponse{TaskId: "task-1", Status: "queued"}, nil
}

func (*gatewayBackend) GetTaskStatus(_ context.Context, req *pb.TaskStatusRequest) (*pb.TaskStatusResponse, error) {
	if req.GetTaskId() == "denied" {
		return nil, status.Error(codes.PermissionDenied, "denied by backend")
	}
	return &pb.TaskStatusResponse{TaskId: req.GetTaskId(), Status: "completed"}, nil
}

func TestGatewayRoutesAndConfiguration(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	backend := grpc.NewServer()
	pb.RegisterFileEngineServer(backend, &gatewayBackend{})
	done := make(chan error, 1)
	go func() { done <- backend.Serve(listener) }()
	t.Cleanup(func() {
		backend.Stop()
		if err := <-done; err != nil {
			t.Errorf("gRPC server: %v", err)
		}
	})
	serveErr := errors.New("HTTP serve failed")
	err = run(t.Context(), listener.Addr().String(), func(server *http.Server) error {
		checkGatewayRoutes(t, server)
		return serveErr
	})
	if !errors.Is(err, serveErr) {
		t.Fatalf("run error=%v, want serve failure", err)
	}
}

func checkGatewayRoutes(t *testing.T, server *http.Server) {
	t.Helper()
	if server.Addr != ":8080" || server.ReadHeaderTimeout != 10*time.Second ||
		server.ReadTimeout != 30*time.Second || server.WriteTimeout != time.Minute || server.IdleTimeout != time.Minute {
		t.Fatalf("unexpected HTTP configuration: %+v", server)
	}
	for _, tc := range []struct {
		method, path, body string
		status             int
		fields             map[string]any
	}{
		{http.MethodPost, "/v1/folders", `{"folderName":"docs"}`, http.StatusOK, map[string]any{"taskId": "task-1", "status": "queued"}},
		{http.MethodGet, "/v1/tasks/requested-id", "", http.StatusOK, map[string]any{"taskId": "requested-id", "status": "completed"}},
		{http.MethodGet, "/v1/tasks/denied", "", http.StatusForbidden, map[string]any{"code": float64(codes.PermissionDenied), "message": "denied by backend"}},
		{http.MethodPost, "/v1/folders", `{`, http.StatusBadRequest, map[string]any{"code": float64(codes.InvalidArgument)}},
		{http.MethodGet, "/unknown", "", http.StatusNotFound, map[string]any{"code": float64(codes.NotFound)}},
	} {
		t.Run(tc.method+tc.path+tc.body, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)).WithContext(ctx)
			req.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			server.Handler.ServeHTTP(response, req)
			if response.Code != tc.status {
				t.Fatalf("HTTP %d, want %d: %s", response.Code, tc.status, response.Body.String())
			}
			var body map[string]any
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			for key, want := range tc.fields {
				if body[key] != want {
					t.Errorf("%s=%v, want %v", key, body[key], want)
				}
			}
		})
	}
}

func TestGatewayRejectsMalformedEndpoint(t *testing.T) {
	err := run(t.Context(), "dns:///%invalid", func(*http.Server) error {
		t.Error("HTTP server started after registration failed")
		return nil
	})
	if err == nil {
		t.Fatal("want registration failure")
	}
}
