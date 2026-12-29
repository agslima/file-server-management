package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	jwtgo "github.com/golang-jwt/jwt/v5"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/agslima/file-server-management/file-engine/internal/adapters/queue/redisq"
	localstorage "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/app/tasks"
	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/authz"
	"github.com/agslima/file-server-management/file-engine/internal/handlers"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
	"github.com/agslima/file-server-management/file-engine/internal/server"
	"github.com/agslima/file-server-management/file-engine/internal/services"
	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

type auditQueueStub struct{}

func (auditQueueStub) EnqueueCreateFolder(_ context.Context, _, _, _, _ string) (string, error) {
	return "task-audit", nil
}

func (auditQueueStub) GetStatus(_ context.Context, _ string) (*redisq.TaskStatus, error) {
	return nil, redisq.ErrTaskNotFound
}

type auditDownloadCaptureStream struct {
	grpc.ServerStream
	ctx     context.Context
	chunks  [][]byte
	sendErr error
	cancel  context.CancelFunc
}

func (s *auditDownloadCaptureStream) Context() context.Context { return s.ctx }

func (s *auditDownloadCaptureStream) Send(chunk *pb.DownloadChunk) error {
	if s.cancel != nil {
		s.cancel()
	}
	if s.sendErr != nil {
		return s.sendErr
	}
	s.chunks = append(s.chunks, append([]byte(nil), chunk.GetData()...))
	return nil
}

func TestAuditEventsEmittedForReadListDownload(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool := mustConnectAuditDB(t, ctx)
	defer pool.Close()
	mustResetAuditEvents(t, ctx, pool)

	root := t.TempDir()
	storage := localstorage.New(root)
	objectService := services.NewObjectService(storage)

	acl := auth.NewInMemoryACLStore()
	if err := acl.SetACL(t.Context(), auth.ACL{
		Path:        "/tenants/acme/projects",
		PrincipalID: "user:alice",
		Permissions: map[auth.Permission]bool{auth.PermList: true, auth.PermRead: true},
	}); err != nil {
		t.Fatalf("set acl: %v", err)
	}

	tenants := auth.NewInMemoryTenantResolver(map[string][]string{"alice": {"acme"}})
	auditor := tasks.NewDualLayerAuditEmitter(logger.New("info"), pool, "")
	h := handlers.NewGRPCHandler(auditQueueStub{}, objectService, nil, acl, tenants, nil, auditor)

	correlationID := fmt.Sprintf("corr-read-audit-%d", time.Now().UnixNano())
	baseCtx := auth.WithAuthContext(context.Background(), auth.AuthContext{UserID: "alice", Roles: []string{}})
	requestCtx := metadata.NewIncomingContext(baseCtx, metadata.Pairs("x-request-id", correlationID))

	if err := storage.CreateFolder(requestCtx, "/tenants/acme/projects"); err != nil {
		t.Fatalf("create folder: %v", err)
	}
	if err := storage.AtomicWrite(requestCtx, "/tenants/acme/projects/readme.txt", bytes.NewBufferString("hello")); err != nil {
		t.Fatalf("write file: %v", err)
	}

	if _, err := h.ListObjects(requestCtx, &pb.ListObjectsRequest{Prefix: "/tenants/acme/projects"}); err != nil {
		t.Fatalf("list objects failed: %v", err)
	}
	stream := &auditDownloadCaptureStream{ctx: requestCtx}
	if err := h.DownloadObject(&pb.DownloadObjectRequest{Path: "/tenants/acme/projects/readme.txt"}, stream); err != nil {
		t.Fatalf("download object failed: %v", err)
	}

	checkReadAuditRows(t, ctx, pool, correlationID)

	const secret = "test-audit-key"
	verifier, err := auth.NewJWTVerifier(secret, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	token, err := jwtgo.NewWithClaims(jwtgo.SigningMethodHS256, jwtgo.MapClaims{
		"sub": "alice", "exp": time.Now().Add(time.Hour).Unix(),
	}).SignedString([]byte(secret))
	if err != nil {
		t.Fatal(err)
	}
	httpServer := server.NewHTTPServer("", "", nil, server.HTTPAuthorization{
		Verifier: verifier, ACLStore: acl, Tenants: tenants,
	}, storage, nil)
	httpServer.DownloadAuditor = auditor
	router := httpServer.Routes(runtime.NewServeMux())
	const file = "/tenants/acme/projects/readme.txt"
	for _, tc := range []struct {
		name, path, result string
		httpCode           int
	}{
		{"complete", file, "success", 200},
		{"missing", file + ".missing", "failed", 404},
		{"foreign", "/tenants/beta/report", "denied", 403},
	} {
		t.Run("http/"+tc.name, func(t *testing.T) {
			id := correlationID + "-http-" + tc.name
			req := httptest.NewRequest(http.MethodGet, "/v1/objects:download?path="+tc.path, http.NoBody)
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("X-Request-Id", id)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != tc.httpCode {
				t.Fatalf("%s: status %d, want %d", id, rec.Code, tc.httpCode)
			}
			checkDownloadRows(t, ctx, pool, id, "http", tc.result)
		})
		t.Run("grpc/"+tc.name, func(t *testing.T) {
			id := correlationID + "-grpc-" + tc.name
			stream := &auditDownloadCaptureStream{ctx: metadata.NewIncomingContext(baseCtx, metadata.Pairs("x-request-id", id))}
			err := h.DownloadObject(&pb.DownloadObjectRequest{Path: tc.path}, stream)
			if (err == nil) != (tc.result == "success") {
				t.Fatalf("%s: unexpected outcome %v", id, err)
			}
			checkDownloadRows(t, ctx, pool, id, "grpc", tc.result)
		})
	}

	id := correlationID + "-send"
	sendCtx, disconnect := context.WithCancel(baseCtx)
	defer disconnect()
	broken := &auditDownloadCaptureStream{
		ctx:     metadata.NewIncomingContext(sendCtx, metadata.Pairs("x-request-id", id)),
		sendErr: io.ErrClosedPipe,
		cancel:  disconnect,
	}
	if err := h.DownloadObject(&pb.DownloadObjectRequest{Path: file}, broken); err == nil {
		t.Fatal("expected send failure")
	}
	checkDownloadRows(t, ctx, pool, id, "grpc", "failed")

	checkDownloadInterceptors(t, ctx, baseCtx, pool, h, verifier, correlationID)
}

func checkReadAuditRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool, correlationID string) {
	t.Helper()
	rows, err := pool.Query(ctx, `SELECT event_type, correlation_id, metadata::text FROM audit_events WHERE correlation_id = $1 AND event_type IN ('object.list','object.read','object.download')`, correlationID)
	if err != nil {
		t.Fatalf("query audit rows: %v", err)
	}
	defer rows.Close()

	seen := map[string]bool{}
	count := 0
	for rows.Next() {
		var eventType, rowCorrelationID, metadataJSON string
		if err := rows.Scan(&eventType, &rowCorrelationID, &metadataJSON); err != nil {
			t.Fatalf("scan audit row: %v", err)
		}
		var meta map[string]any
		if err := json.Unmarshal([]byte(metadataJSON), &meta); err != nil {
			t.Fatalf("decode metadata json: %v", err)
		}
		count++
		seen[eventType] = true
		if rowCorrelationID == "" || meta["tenant_id"] != "acme" || meta["actor_id"] != "alice" || meta["action"] != eventType || meta["result"] == nil || meta["result"] == "" {
			t.Fatalf("expected required audit metadata fields for event %q, got correlation_id=%q metadata=%s", eventType, rowCorrelationID, metadataJSON)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate audit rows: %v", err)
	}
	if count != 3 {
		t.Fatalf("expected exactly 3 audit rows for read/list/download, got %d", count)
	}
	for _, action := range []string{"object.list", "object.read", "object.download"} {
		if !seen[action] {
			t.Fatalf("expected action %q in audit rows", action)
		}
	}
}

func checkDownloadInterceptors(t *testing.T, ctx, baseCtx context.Context, pool *pgxpool.Pool, h *handlers.GRPCHandler, verifier *auth.JWTVerifier, correlationID string) {
	t.Helper()
	// The stream interceptor can reject before the generated handler dispatches.
	id := correlationID + "-interceptor"
	blocked := &auditDownloadCaptureStream{ctx: metadata.NewIncomingContext(baseCtx, metadata.Pairs("x-request-id", id))}
	info := &grpc.StreamServerInfo{FullMethod: "/fileengine.FileEngine/DownloadObject"}
	err := authz.GRPCAuthZStreamInterceptor(auth.NewInMemoryACLStore())(h, blocked, info, func(_ any, s grpc.ServerStream) error {
		return s.RecvMsg(&pb.DownloadObjectRequest{})
	})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("interceptor: %v", err)
	}
	checkDownloadRows(t, ctx, pool, id, "grpc", "denied")

	id = correlationID + "-anonymous"
	anonymous := &auditDownloadCaptureStream{ctx: metadata.NewIncomingContext(ctx, metadata.Pairs("x-request-id", id))}
	err = auth.GRPCStreamAuthInterceptor(verifier)(h, anonymous, info, func(any, grpc.ServerStream) error {
		t.Fatal("unauthenticated stream reached handler")
		return nil
	})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("authentication: %v", err)
	}
	var anonymousDenials int
	err = pool.QueryRow(ctx, `SELECT count(*) FROM audit_events WHERE correlation_id = $1
		AND event_type = 'object.download.denied' AND metadata->>'reason' = 'authentication'
		AND NOT (metadata ? 'tenant_id' OR metadata ? 'actor_id')`, id).Scan(&anonymousDenials)
	if err != nil || anonymousDenials != 1 {
		t.Fatalf("anonymous denials: %d, err=%v", anonymousDenials, err)
	}
}

func (s *auditDownloadCaptureStream) RecvMsg(dst any) error {
	dst.(*pb.DownloadObjectRequest).Path = "/tenants/acme/projects/readme.txt"
	return nil
}

func checkDownloadRows(t *testing.T, ctx context.Context, pool *pgxpool.Pool, id, transport, result string) {
	t.Helper()
	event := "object.download"
	if result != "success" {
		event += "." + result
	}
	var total, matched, attempts int
	err := pool.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE event_type LIKE 'object.download%'),
		count(*) FILTER (WHERE event_type = $2 AND metadata->>'result' = $3
			AND metadata->>'transport' = $4 AND metadata->>'actor_id' = 'alice'
			AND metadata->>'action' = 'object.download' AND metadata->>'resource_sha256' <> ''
			AND (($3 = 'denied' AND NOT (metadata ? 'tenant_id'))
				OR ($3 <> 'denied' AND metadata->>'tenant_id' = 'acme'))),
		count(*) FILTER (WHERE event_type = 'object.read' AND metadata->>'result' = 'attempt')
		FROM audit_events WHERE correlation_id = $1`, id, event, result, transport).Scan(&total, &matched, &attempts)
	wantAttempts := 1
	if result == "denied" {
		wantAttempts = 0
	}
	if err != nil || total != 1 || matched != 1 || attempts != wantAttempts {
		t.Fatalf("%s: total=%d matching=%d attempts=%d err=%v", id, total, matched, attempts, err)
	}
}
