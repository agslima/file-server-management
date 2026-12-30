package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/grpc"

	"github.com/agslima/file-server-management/file-engine/internal/adapters/queue/redisq"
	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/authz"
	"github.com/agslima/file-server-management/file-engine/internal/handlers"
	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

type denialContractQueue struct {
	enqueues int
}

func (q *denialContractQueue) EnqueueCreateFolder(context.Context, string, string, string, string) (string, error) {
	q.enqueues++
	return "unexpected-task", nil
}

func (q *denialContractQueue) GetStatus(context.Context, string) (*redisq.TaskStatus, error) {
	return nil, redisq.ErrTaskNotFound
}

// Exercise the real permission interceptor, membership handler and HTTP error
// encoder against the same vectors consumed by Laravel and Compose acceptance.
func TestGatewayCreateFolderDenialContract(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "backend", "tests", "Fixtures", "create-folder-denials.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		SchemaVersion int                 `json:"schema_version"`
		Memberships   map[string][]string `json:"memberships"`
		Cases         []struct {
			ID             string         `json:"id"`
			Actor          string         `json:"actor"`
			Roles          []string       `json:"roles"`
			ParentPath     string         `json:"parent_path"`
			FolderName     string         `json:"folder_name"`
			RequestedBy    string         `json:"requested_by"`
			RequestID      string         `json:"request_id"`
			ExpectedStatus int            `json:"expected_status"`
			ExpectedBody   map[string]any `json:"expected_body"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.SchemaVersion != 1 || len(fixture.Cases) != 3 {
		t.Fatal("invalid or incomplete denial contract")
	}

	for _, tc := range fixture.Cases {
		t.Run(tc.ID, func(t *testing.T) {
			queue := &denialContractQueue{}
			acl := auth.NewInMemoryACLStore()
			handler := handlers.NewGRPCHandler(queue, nil, nil, acl, auth.NewInMemoryTenantResolver(fixture.Memberships), nil, nil)
			ctx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: tc.Actor, Roles: tc.Roles})
			req := &pb.CreateFolderRequest{ParentPath: tc.ParentPath, FolderName: tc.FolderName, RequestedBy: tc.RequestedBy}
			resp, err := authz.GRPCAuthZInterceptor(acl)(ctx, req, &grpc.UnaryServerInfo{
				FullMethod: pb.FileEngine_CreateFolder_FullMethodName,
			}, func(ctx context.Context, req any) (any, error) {
				request, ok := req.(*pb.CreateFolderRequest)
				if !ok {
					t.Fatal("unexpected request type")
				}
				return handler.CreateFolder(ctx, request)
			})
			if err == nil || queue.enqueues != 0 {
				t.Fatalf("denial contract reached enqueue or returned success: response=%v error=%v enqueues=%d", resp, err, queue.enqueues)
			}

			httpReq := httptest.NewRequest(http.MethodPost, "/v1/folders", nil)
			httpReq.Header.Set("X-Request-Id", tc.RequestID)
			recorder := httptest.NewRecorder()
			mux := runtime.NewServeMux()
			_, marshaler := runtime.MarshalerForRequest(mux, httpReq)
			gatewayErrorHandler(ctx, mux, marshaler, recorder, httpReq, err)

			var body map[string]any
			if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if recorder.Code != http.StatusForbidden || recorder.Code != tc.ExpectedStatus || !reflect.DeepEqual(body, tc.ExpectedBody) {
				t.Fatalf("unexpected denial contract: status=%d body=%v want %d %v", recorder.Code, body, tc.ExpectedStatus, tc.ExpectedBody)
			}
		})
	}
}
