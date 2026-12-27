package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	scanner "github.com/agslima/file-server-management/file-engine/internal/adapters/security"
	local "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/app/tasks"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
	"github.com/agslima/file-server-management/file-engine/internal/observability"
	"github.com/agslima/file-server-management/file-engine/internal/services"
)

func TestRetirementReplayAfterAuditSinkFailure(t *testing.T) {
	root := t.TempDir()
	deadLetter := filepath.Join(t.TempDir(), "audit.ndjson")
	t.Setenv("AUDIT_IMMUTABLE_SINK_TYPE", "file")
	t.Setenv("AUDIT_SINK_RETRY_ATTEMPTS", "1")
	t.Setenv("AUDIT_DEAD_LETTER_PATH", deadLetter)
	h, _, _ := pendingUploadServer(t)
	// A directory cannot be opened for append, even when tests run as root.
	h.UploadAuditor = tasks.NewDualLayerAuditEmitter(logger.New("debug"), nil, t.TempDir())
	newService := func() *services.UploadService {
		svc := services.NewUploadService(local.New(root), scanner.NewMalwareScannerStub(), services.UploadPolicy{RequireCleanScan: true})
		svc.ConfigurePublicationRecovery()
		return svc
	}
	h.Uploads = newService()
	h.Uploads.SetGovernanceSource(services.GovernancePolicy{PathHolds: []string{"/tenants/acme"}}, "mismatch")
	if !h.Uploads.CheckGovernanceDrift("alice") {
		t.Fatal("expected cleanup to be blocked")
	}
	const payload = "original"
	send := func(want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/v1/upload?path=/tenants/acme/docs/report.txt", strings.NewReader(payload))
		r.Header.Set("Authorization", signedToken(t, pendingSecret))
		r.Header.Set("X-Idempotency-Key", "audit-failure")
		w := httptest.NewRecorder()
		h.handleUpload(w, r)
		if w.Code != want {
			t.Fatalf("expected %d, got %d %s", want, w.Code, w.Body)
		}
		return w
	}
	uploaded := func() int64 { return observability.DefaultMetrics.TenantUsageSnapshot()["acme"]["uploaded_bytes"] }
	before := uploaded()
	var result map[string]string
	if err := json.Unmarshal(send(http.StatusAccepted).Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result["status"] != services.PublishedCleanupPending || result["operation_id"] == "" {
		t.Fatal(result)
	}
	send(http.StatusAccepted)
	h.Uploads = newService()
	send(http.StatusCreated)
	send(http.StatusCreated)
	if delta := uploaded() - before; delta != int64(len(payload)) {
		t.Fatalf("charged %d bytes", delta)
	}
	assertPendingDeadLetter(t, deadLetter, result["operation_id"])
}

func assertPendingDeadLetter(t *testing.T, file, operation string) {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	// Unmarshal rejects an extra record, including a duplicate on replay.
	var envelope struct {
		Payload string `json:"payload_line"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatal(err)
	}
	var event struct {
		Event    string            `json:"event"`
		Metadata map[string]string `json:"metadata"`
	}
	if err := json.Unmarshal([]byte(envelope.Payload), &event); err != nil {
		t.Fatal(err)
	}
	if event.Event != "upload.published_cleanup_pending" || event.Metadata["operation_id"] != operation || event.Metadata["tenant_id"] != "acme" {
		t.Fatalf("unexpected audit %+v", event)
	}
}
