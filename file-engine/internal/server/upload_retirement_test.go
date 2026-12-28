package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	adaptersecurity "github.com/agslima/file-server-management/file-engine/internal/adapters/security"
	localstorage "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/services"
	"github.com/agslima/file-server-management/file-engine/internal/testutil/staging"
)

const pendingSecret = "test-secret"

func pendingUploadServer(t *testing.T) (*HTTPServer, *staging.FailedDelete, *uploadAuditSpy) {
	t.Helper()

	st := &staging.FailedDelete{Storage: localstorage.New(t.TempDir())}
	svc := services.NewUploadService(st, adaptersecurity.NewMalwareScannerStub(), services.UploadPolicy{RequireCleanScan: true, RequestTimeout: time.Second})
	v, err := auth.NewJWTVerifier(pendingSecret, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	acl := auth.NewInMemoryACLStore()
	if err := acl.SetACL(t.Context(), auth.ACL{Path: "/tenants/acme", PrincipalID: "role:viewer", Permissions: map[auth.Permission]bool{auth.PermWrite: true}}); err != nil {
		t.Fatal(err)
	}
	audit := &uploadAuditSpy{}
	h := &HTTPServer{Verifier: v, ACLStore: acl, Uploads: svc, UploadAuditor: audit, Tenants: auth.NewInMemoryTenantResolver(map[string][]string{"alice": {"acme"}})}
	h.MaxUploadBytes = 1024
	h.sem = make(chan struct{}, 1)
	return h, st, audit
}

func TestDirectPublishedCleanupPending(t *testing.T) {
	h, st, audit := pendingUploadServer(t)
	var operation string
	for range 2 {
		r := httptest.NewRequest(http.MethodPost, "/v1/upload?path=/tenants/acme/docs/report.txt", strings.NewReader("hello clean"))
		r.Header.Set("Authorization", signedToken(t, pendingSecret))
		r.Header.Set("X-Idempotency-Key", "direct-pending")
		w := httptest.NewRecorder()
		h.handleUpload(w, r)
		var body map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusAccepted || body["status"] != services.PublishedCleanupPending || body["operation_id"] == "" {
			t.Fatalf("pending response: %d %s (%v)", w.Code, w.Body, err)
		}
		if operation != "" && operation != body["operation_id"] {
			t.Fatal("replay changed operation ID")
		}
		operation = body["operation_id"]
	}
	assertPendingEffects(t, st, audit)
}

func TestPublishedCleanupPendingReplay(t *testing.T) {
	h, st, audit := pendingUploadServer(t)
	svc := h.Uploads
	id, err := svc.StartResumableUpload("/tenants/acme/docs/report.txt", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.UploadChunk(id, 0, []byte("hello clean")); err != nil {
		t.Fatal(err)
	}
	var operation string
	for range 2 {
		r := httptest.NewRequest(http.MethodPost, "/v1/uploads/"+id+":complete", http.NoBody)
		r.Header.Set("Authorization", signedToken(t, pendingSecret))
		r.Header.Set("X-Idempotency-Key", "complete-pending")
		r.Header.Set("X-Request-Id", "req-compat-1")
		w := httptest.NewRecorder()
		h.handleUploadComplete(w, r)
		if w.Code != http.StatusAccepted {
			t.Fatalf("expected 202, got %d %s", w.Code, w.Body)
		}
		var body map[string]string
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["stage_path"] == "" || body["upload_id"] != id || body["operation_id"] == "" || (operation != "" && body["operation_id"] != operation) {
			t.Fatalf("unstable identity: %v", body)
		}
		operation = body["operation_id"]
		body["operation_id"], body["upload_id"], body["stage_path"] = "<operation_id>", "<upload_id>", "<stage_path>"
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		assertMatchesFixture(t, raw, "upload_cleanup_pending.json")
	}
	assertPendingEffects(t, st, audit)
}

func assertPendingEffects(t *testing.T, st *staging.FailedDelete, audit *uploadAuditSpy) {
	t.Helper()
	if st.Publications != 1 || st.Retirements != 1 {
		t.Fatalf("repeated effects: %+v", st)
	}
	if len(audit.events) != 1 || audit.events[0] != "upload.published_cleanup_pending" {
		t.Fatalf("unexpected audit: %v", audit.events)
	}
}
