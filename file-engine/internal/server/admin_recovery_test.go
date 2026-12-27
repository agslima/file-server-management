package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	scanner "github.com/agslima/file-server-management/file-engine/internal/adapters/security"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/services"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

func checkAdminRequest(t *testing.T, handler http.HandlerFunc, method, url, token, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, url, strings.NewReader(body))
	req.Header.Set("Authorization", token)
	w := httptest.NewRecorder()
	handler(w, req)
	if w.Code != want {
		t.Fatalf("%s %s: want %d, got %d %s", method, url, want, w.Code, w.Body)
	}
	return w
}

func TestAdminRequestGuards(t *testing.T) {
	h, _, _ := pendingUploadServer(t)
	uploads := h.Uploads
	h.Uploads = nil
	admin := signAdminToken(t, pendingSecret)
	viewer := signedToken(t, pendingSecret)
	for _, tc := range []struct {
		url, method string
		handler     http.HandlerFunc
	}{
		{"/admin/v1/tenants", http.MethodPost, h.handleAdminTenants},
		{"/admin/v1/users", http.MethodPost, h.handleAdminUsers},
		{"/admin/v1/roles", http.MethodPost, h.handleAdminRoles},
		{"/admin/v1/memberships", http.MethodPost, h.handleAdminMemberships},
		{"/admin/v1/access-review", http.MethodGet, h.handleAccessReview},
		{"/admin/v1/scan-dlq", http.MethodGet, h.handleScanDLQ},
		{"/admin/v1/quarantine:cleanup", http.MethodPost, h.handleQuarantineCleanup},
		{"/admin/v1/quarantine:restore", http.MethodPost, h.handleQuarantineRestore},
		{"/admin/v1/lifecycle:cleanup", http.MethodPost, h.handleLifecycleCleanup},
		{"/admin/v1/governance:delete", http.MethodPost, h.handleGovernanceDelete},
		{"/admin/v1/governance:effective", http.MethodGet, h.handleGovernanceEffective},
		{"/admin/v1/governance:drift-check", http.MethodPost, h.handleGovernanceDriftCheck},
		{"/admin/v1/governance:policy", http.MethodPost, h.handleGovernancePolicyUpdate},
		{"/admin/v1/integrity:verify", http.MethodPost, h.handleIntegrityVerify},
		{"/v1/objects:move", http.MethodPost, h.handleObjectMove},
	} {
		t.Run(tc.url, func(t *testing.T) {
			checkAdminRequest(t, tc.handler, tc.method, tc.url, "", "", http.StatusUnauthorized)
			checkAdminRequest(t, tc.handler, tc.method, tc.url, viewer, "", http.StatusForbidden)
			checkAdminRequest(t, tc.handler, tc.method, tc.url, admin, "", http.StatusServiceUnavailable)
			// Membership changes check store readiness before dispatching the method.
			if tc.url != "/admin/v1/memberships" {
				h.Uploads = uploads
				defer func() { h.Uploads = nil }()
				checkAdminRequest(t, tc.handler, http.MethodPatch, tc.url, admin, "", http.StatusMethodNotAllowed)
			}
		})
	}
}

func TestAdminInvalidRequests(t *testing.T) {
	h, st, _ := pendingUploadServer(t)
	admin := signAdminToken(t, pendingSecret)
	for _, tc := range []struct {
		method, url, body string
		handler           http.HandlerFunc
	}{
		{http.MethodPost, "/admin/v1/scan-dlq", "{}", h.handleScanDLQ},
		{http.MethodDelete, "/admin/v1/scan-dlq", "{", h.handleScanDLQ},
		{http.MethodPost, "/admin/v1/quarantine:cleanup?ttl_seconds=0", "", h.handleQuarantineCleanup},
		{http.MethodPost, "/admin/v1/quarantine:restore", "{", h.handleQuarantineRestore},
		{http.MethodPost, "/admin/v1/quarantine:restore", `{"path":" "}`, h.handleQuarantineRestore},
		{http.MethodPost, "/admin/v1/quarantine:restore", `{"path":"../outside"}`, h.handleQuarantineRestore},
		{http.MethodPost, "/admin/v1/governance:policy", "{", h.handleGovernancePolicyUpdate},
		{http.MethodPost, "/admin/v1/governance:policy", `{"policy":{"default":{"quota_bytes":-1}}}`, h.handleGovernancePolicyUpdate},
		{http.MethodGet, "/admin/v1/governance:effective?tenant_id=%20", "", h.handleGovernanceEffective},
		{http.MethodGet, "/admin/tenants//evidence", "", h.handleTenantEvidence},
		{http.MethodPost, "/admin/v1/integrity:verify?sample_size=0", "", h.handleIntegrityVerify},
		{http.MethodPost, "/admin/v1/integrity:verify?failure_threshold=-1", "", h.handleIntegrityVerify},
		{http.MethodPost, "/v1/objects:delete", "{}", h.handleObjectDelete},
		{http.MethodPost, "/v1/objects:move", "{", h.handleObjectMove},
		{http.MethodPost, "/v1/objects:move", "{}", h.handleObjectMove},
		{http.MethodPost, "/v1/objects:move", `{"source_path":"../x","destination_path":"/tenants/acme/y"}`, h.handleObjectMove},
		{http.MethodPost, "/v1/objects:move", `{"source_path":"/tenants/acme/x","destination_path":"../y"}`, h.handleObjectMove},
	} {
		t.Run(tc.url, func(t *testing.T) {
			checkAdminRequest(t, tc.handler, tc.method, tc.url, admin, tc.body, http.StatusBadRequest)
		})
	}
	if st.Publications != 0 || st.Retirements != 0 {
		t.Fatal("invalid requests caused storage effects")
	}
}

func TestAdminReportGuards(t *testing.T) {
	h, _, _ := pendingUploadServer(t)
	admin := signAdminToken(t, pendingSecret)
	for url, handler := range map[string]http.HandlerFunc{
		"/admin/v1/cost:tenants":       h.handleTenantCostReport,
		"/admin/tenants/acme/evidence": h.handleTenantEvidence,
	} {
		checkAdminRequest(t, handler, http.MethodGet, url, signedToken(t, pendingSecret), "", http.StatusForbidden)
		checkAdminRequest(t, handler, http.MethodPost, url, admin, "", http.StatusMethodNotAllowed)
	}
	checkAdminRequest(t, h.handleTenantEvidence, http.MethodGet, "/admin/tenants/acme/missing", admin, "", http.StatusNotFound)
}

type retryScanner struct{ first bool }

func (s *retryScanner) Scan(ctx context.Context, name string, content io.Reader) (ports.MalwareScanResult, error) {
	if s.first {
		s.first = false
		return (failScanner{}).Scan(ctx, name, content)
	}
	return scanner.NewMalwareScannerStub().Scan(ctx, name, content)
}

const scanQueueURL = "/admin/v1/scan-dlq"

func seedScanFailure(t *testing.T, h *HTTPServer, stagingStore storage.Storage) (services.UploadMetadata, string) {
	t.Helper()
	h.Uploads = services.NewUploadService(stagingStore, &retryScanner{first: true}, services.UploadPolicy{RequireCleanScan: true, ScanRetryAttempts: 1})
	meta, err := h.Uploads.Upload(t.Context(), "/tenants/acme/docs/test.txt", []byte("payload"))
	entries := h.Uploads.ListScanDLQ(false)
	if err == nil || meta.ScanStatus != ports.MalwareStatusQuarantined || len(entries) != 1 {
		t.Fatalf("quarantine: %+v %v entries=%v", meta, err, entries)
	}
	return meta, fmt.Sprintf(`{"id":%q}`, entries[0].ID)
}

func TestAdminRecoveryPendingCleanup(t *testing.T) {
	for _, flow := range []string{"retry", "restore"} {
		t.Run(flow, func(t *testing.T) {
			h, st, audit := pendingUploadServer(t)
			meta, body := seedScanFailure(t, h, st)
			handler, url := h.handleScanDLQ, scanQueueURL
			if flow == "restore" {
				handler, url = h.handleQuarantineRestore, "/admin/v1/quarantine:restore"
				body = fmt.Sprintf(`{"path":%q}`, meta.Path)
			}
			w := checkAdminRequest(t, handler, http.MethodPost, url, signAdminToken(t, pendingSecret), body, http.StatusAccepted)
			var got map[string]string
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got["operation_id"] != meta.OperationID || got["path"] != meta.Path || got["status"] != services.PublishedCleanupPending || got["scan_status"] != "clean" {
				t.Fatalf("unexpected recovery: %v", got)
			}
			assertPendingEffects(t, st, audit)
		})
	}
}

func TestAdminScanQueueDecisions(t *testing.T) {
	admin := signAdminToken(t, pendingSecret)
	for _, tc := range []struct {
		method    string
		status    int
		published bool
	}{
		{http.MethodPost, http.StatusOK, true},
		{http.MethodDelete, http.StatusNoContent, false},
	} {
		t.Run(tc.method, func(t *testing.T) {
			h, st, _ := pendingUploadServer(t)
			meta, body := seedScanFailure(t, h, st.Storage)
			w := checkAdminRequest(t, h.handleScanDLQ, tc.method, scanQueueURL, admin, body, tc.status)
			if tc.method == http.MethodPost {
				assertScanRetryResponse(t, w, meta.Path)
			}
			assertScanQueueStorage(t, st, meta, tc.published)
			if len(h.Uploads.ListScanDLQ(false)) != 0 {
				t.Fatal("entry remains open")
			}
			checkAdminRequest(t, h.handleScanDLQ, http.MethodPost, scanQueueURL, admin, body, http.StatusFailedDependency)
			checkAdminRequest(t, h.handleScanDLQ, http.MethodDelete, scanQueueURL, admin, `{"id":"unknown"}`, http.StatusNotFound)
		})
	}
}

func assertScanRetryResponse(t *testing.T, w *httptest.ResponseRecorder, path string) {
	t.Helper()
	var result map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode retry response: %v", err)
	}
	if result["status"] != "retried" || result["path"] != path || result["scan_status"] != "clean" {
		t.Fatalf("unexpected retry response: %s", w.Body)
	}
}

func assertScanQueueStorage(t *testing.T, st storage.Storage, meta services.UploadMetadata, published bool) {
	t.Helper()
	if found, err := st.Exists(t.Context(), meta.Path); err != nil || found != published {
		t.Fatalf("published=%v err=%v", found, err)
	}
	if found, err := st.Exists(t.Context(), meta.StagePath); err != nil || found == published {
		t.Fatalf("staged=%v err=%v", found, err)
	}
}
