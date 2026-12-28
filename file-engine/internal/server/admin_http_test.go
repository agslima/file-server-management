package server

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	jwtgo "github.com/golang-jwt/jwt/v5"

	adaptersecurity "github.com/agslima/file-server-management/file-engine/internal/adapters/security"
	localstorage "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/services"
)

type failScanner struct{}

func (failScanner) Scan(_ context.Context, _ string, content io.Reader) (ports.MalwareScanResult, error) {
	if _, err := io.Copy(io.Discard, content); err != nil {
		return ports.MalwareScanResult{}, err
	}
	return ports.MalwareScanResult{}, context.DeadlineExceeded
}

func signAdminToken(t *testing.T, secret string) string {
	t.Helper()
	tk := jwtgo.NewWithClaims(jwtgo.SigningMethodHS256, jwtgo.MapClaims{"sub": "alice", "roles": []string{"admin"}, "exp": time.Now().Add(time.Hour).Unix()})
	signed, err := tk.SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return "Bearer " + signed
}

func TestAdminTenantRequiresAuth(t *testing.T) {
	verifier, _ := auth.NewJWTVerifier("secret", "", "", "")
	h := &HTTPServer{Verifier: verifier}
	req := httptest.NewRequest(http.MethodPost, "/admin/v1/tenants", strings.NewReader(`{"id":"acme","name":"Acme"}`))
	rr := httptest.NewRecorder()
	h.handleAdminTenants(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 got %d", rr.Code)
	}
}

func TestAdminTenantReturnsServiceUnavailableWithoutStore(t *testing.T) {
	verifier, _ := auth.NewJWTVerifier("secret", "", "", "")
	h := &HTTPServer{Verifier: verifier}
	req := httptest.NewRequest(http.MethodPost, "/admin/v1/tenants", strings.NewReader(`{"id":"acme","name":"Acme"}`))
	req.Header.Set("Authorization", signAdminToken(t, "secret"))
	rr := httptest.NewRecorder()
	h.handleAdminTenants(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 got %d", rr.Code)
	}
}

func TestScanDLQListEndpoint(t *testing.T) {
	verifier, _ := auth.NewJWTVerifier("secret", "", "", "")
	st := localstorage.New(t.TempDir())
	uploads := services.NewUploadService(st, failScanner{}, services.UploadPolicy{RequireCleanScan: true, RequestTimeout: 5 * time.Second, ScanRetryAttempts: 1, ScanRetryBackoff: time.Millisecond})
	meta, err := uploads.Upload(t.Context(), "/tenants/acme/docs/a.txt", []byte("x"))
	if err == nil || meta.ScanStatus != ports.MalwareStatusQuarantined {
		t.Fatalf("expected scanner failure to quarantine upload, got %q, %v", meta.ScanStatus, err)
	}
	h := &HTTPServer{Verifier: verifier, Uploads: uploads}

	req := httptest.NewRequest(http.MethodGet, "/admin/v1/scan-dlq", http.NoBody)
	req.Header.Set("Authorization", signAdminToken(t, "secret"))
	rr := httptest.NewRecorder()
	h.handleScanDLQ(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 got %d", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "scan-dlq-") {
		t.Fatalf("expected dlq payload, got %s", rr.Body.String())
	}
}

func TestQuarantineCleanupEndpoint(t *testing.T) {
	verifier, _ := auth.NewJWTVerifier("secret", "", "", "")
	st := localstorage.New(t.TempDir())
	if err := st.AtomicWrite(context.Background(), "/quarantine/acme/old.bin", bytes.NewBufferString("x")); err != nil {
		t.Fatalf("seed: %v", err)
	}
	uploads := services.NewUploadService(st, nil, services.UploadPolicy{RequestTimeout: time.Second})
	h := &HTTPServer{Verifier: verifier, Uploads: uploads}

	req := httptest.NewRequest(http.MethodPost, "/admin/v1/quarantine:cleanup?ttl_seconds=1", http.NoBody)
	req.Header.Set("Authorization", signAdminToken(t, "secret"))
	rr := httptest.NewRecorder()
	h.handleQuarantineCleanup(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 got %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestGovernanceDeleteEndpointBlockedByRetention(t *testing.T) {
	verifier, _ := auth.NewJWTVerifier("secret", "", "", "")
	st := localstorage.New(t.TempDir())
	uploads := services.NewUploadService(st, nil, services.UploadPolicy{RequestTimeout: time.Second})
	if err := uploads.SetGovernancePolicy(services.GovernancePolicy{Default: services.TenantGovernancePolicy{RetentionSeconds: 3600}, Tenants: map[string]services.TenantGovernancePolicy{}}); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	if _, err := uploads.Upload(context.Background(), "/tenants/acme/docs/a.txt", []byte("x")); err != nil {
		t.Fatalf("upload seed: %v", err)
	}
	h := &HTTPServer{Verifier: verifier, Uploads: uploads}

	req := httptest.NewRequest(http.MethodPost, "/admin/v1/governance:delete", strings.NewReader(`{"path":"/tenants/acme/docs/a.txt"}`))
	req.Header.Set("Authorization", signAdminToken(t, "secret"))
	rr := httptest.NewRecorder()
	h.handleGovernanceDelete(rr, req)
	if rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 got %d body=%s", rr.Code, rr.Body.String())
	}
}

func TestLifecycleCleanupEndpoint(t *testing.T) {
	verifier, _ := auth.NewJWTVerifier("secret", "", "", "")
	st := localstorage.New(t.TempDir())
	if err := st.AtomicWrite(context.Background(), "/staging/acme/old.bin", bytes.NewBufferString("x")); err != nil {
		t.Fatalf("seed staging: %v", err)
	}
	uploads := services.NewUploadService(st, nil, services.UploadPolicy{RequestTimeout: time.Second})
	if err := uploads.SetGovernancePolicy(services.GovernancePolicy{Default: services.TenantGovernancePolicy{}, Tenants: map[string]services.TenantGovernancePolicy{}, Lifecycle: services.LifecyclePolicy{OrphanStagingTTLSeconds: 1}}); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	h := &HTTPServer{Verifier: verifier, Uploads: uploads}

	req := httptest.NewRequest(http.MethodPost, "/admin/v1/lifecycle:cleanup", http.NoBody)
	req.Header.Set("Authorization", signAdminToken(t, "secret"))
	rr := httptest.NewRecorder()
	h.handleLifecycleCleanup(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 got %d body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "staging") {
		t.Fatalf("expected staging report, got %s", rr.Body.String())
	}
}

func TestGovernanceEffectiveEndpoint(t *testing.T) {
	verifier, _ := auth.NewJWTVerifier("secret", "", "", "")
	st := localstorage.New(t.TempDir())
	uploads := services.NewUploadService(st, nil, services.UploadPolicy{RequestTimeout: time.Second})
	if err := uploads.SetGovernancePolicy(services.GovernancePolicy{Default: services.TenantGovernancePolicy{ArchiveAfterDays: 30}, Tenants: map[string]services.TenantGovernancePolicy{"acme": {ArchiveAfterDays: 7}}}); err != nil {
		t.Fatalf("set policy: %v", err)
	}
	h := &HTTPServer{Verifier: verifier, Uploads: uploads}

	req := httptest.NewRequest(http.MethodGet, "/admin/v1/governance:effective?tenant_id=acme", http.NoBody)
	req.Header.Set("Authorization", signAdminToken(t, "secret"))
	rr := httptest.NewRecorder()
	h.handleGovernanceEffective(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 got %d body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "archive_after_days") {
		t.Fatalf("expected effective policy payload, got %s", rr.Body.String())
	}
}

func TestGovernanceDriftCheckEndpoint(t *testing.T) {
	verifier, _ := auth.NewJWTVerifier("secret", "", "", "")
	st := localstorage.New(t.TempDir())
	uploads := services.NewUploadService(st, nil, services.UploadPolicy{RequestTimeout: time.Second})
	if err := uploads.SetGovernancePolicy(services.GovernancePolicy{Default: services.TenantGovernancePolicy{QuotaBytes: 10}, Tenants: map[string]services.TenantGovernancePolicy{}}); err != nil {
		t.Fatalf("set runtime policy: %v", err)
	}
	uploads.SetGovernanceSource(services.GovernancePolicy{Default: services.TenantGovernancePolicy{QuotaBytes: 99}, Tenants: map[string]services.TenantGovernancePolicy{}}, "v1")
	h := &HTTPServer{Verifier: verifier, Uploads: uploads}

	req := httptest.NewRequest(http.MethodPost, "/admin/v1/governance:drift-check", http.NoBody)
	req.Header.Set("Authorization", signAdminToken(t, "secret"))
	rr := httptest.NewRecorder()
	h.handleGovernanceDriftCheck(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 got %d body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "drift_detected") {
		t.Fatalf("expected drift response payload, got %s", rr.Body.String())
	}
}

func TestObjectMoveEndpoint(t *testing.T) {
	verifier, _ := auth.NewJWTVerifier("secret", "", "", "")
	st := localstorage.New(t.TempDir())
	uploads := services.NewUploadService(st, nil, services.UploadPolicy{RequestTimeout: time.Second})
	if _, err := uploads.Upload(context.Background(), "/tenants/acme/docs/a.txt", []byte("x")); err != nil {
		t.Fatalf("upload seed: %v", err)
	}
	h := &HTTPServer{Verifier: verifier, Uploads: uploads}

	req := httptest.NewRequest(http.MethodPost, "/v1/objects:move", strings.NewReader(`{"source_path":"/tenants/acme/docs/a.txt","destination_path":"/tenants/acme/docs/b.txt"}`))
	req.Header.Set("Authorization", signAdminToken(t, "secret"))
	rr := httptest.NewRecorder()
	h.handleObjectMove(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 got %d body=%s", rr.Code, rr.Body.String())
	}

	if _, err := st.Open(context.Background(), "/tenants/acme/docs/a.txt"); err == nil {
		t.Fatalf("expected source object to be moved away")
	}
	dstReader, err := st.Open(context.Background(), "/tenants/acme/docs/b.txt")
	if err != nil {
		t.Fatalf("expected destination object to exist: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := dstReader.Close(); closeErr != nil {
			t.Errorf("close destination object: %v", closeErr)
		}
	})
	buf := new(bytes.Buffer)
	if _, err := buf.ReadFrom(dstReader); err != nil {
		t.Fatalf("read destination object: %v", err)
	}
	if buf.String() != "x" {
		t.Fatalf("expected destination content x, got %q", buf.String())
	}
}

type quarantineRestoreScanner struct {
	calls int
	clean bool
}

func (s *quarantineRestoreScanner) Scan(_ context.Context, _ string, content io.Reader) (ports.MalwareScanResult, error) {
	if _, err := io.Copy(io.Discard, content); err != nil {
		return ports.MalwareScanResult{}, err
	}
	s.calls++
	if s.calls > 1 && s.clean {
		return ports.MalwareScanResult{Status: ports.MalwareStatusClean, Engine: "rescan"}, nil
	}
	return ports.MalwareScanResult{Status: ports.MalwareStatusInfected, Engine: "initial"}, nil
}

func TestQuarantineRestoreEndpoint(t *testing.T) {
	for _, tc := range []struct {
		name    string
		payload string
		clean   bool
	}{
		{name: "false_denied", payload: `{"path":"/tenants/acme/docs/restore.txt","force_reprocess":false}`},
		{name: "true_denied", payload: `{"path":"/tenants/acme/docs/restore.txt","force_reprocess":true}`},
		{name: "omitted_denied", payload: `{"path":"/tenants/acme/docs/restore.txt"}`},
		{name: "false_clean", payload: `{"path":"/tenants/acme/docs/restore.txt","force_reprocess":false}`, clean: true},
		{name: "true_clean", payload: `{"path":"/tenants/acme/docs/restore.txt","force_reprocess":true}`, clean: true},
		{name: "omitted_clean", payload: `{"path":"/tenants/acme/docs/restore.txt"}`, clean: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runQuarantineRestoreEndpoint(t, tc.payload, tc.clean)
		})
	}
}

func runQuarantineRestoreEndpoint(t *testing.T, payload string, clean bool) {
	t.Helper()
	ctx := context.Background()
	const path = "/tenants/acme/docs/restore.txt"
	verifier, _ := auth.NewJWTVerifier("secret", "", "", "")
	st := localstorage.New(t.TempDir())
	scanner := &quarantineRestoreScanner{clean: clean}
	uploads := services.NewUploadService(st, scanner, services.UploadPolicy{RequestTimeout: time.Second, RequireCleanScan: true})
	meta, err := uploads.Upload(ctx, path, []byte("payload"))
	if err == nil || meta.ScanStatus != ports.MalwareStatusQuarantined {
		t.Fatalf("expected upload to quarantine, got %+v, err=%v", meta, err)
	}
	h := &HTTPServer{Verifier: verifier, Uploads: uploads}

	req := httptest.NewRequest(http.MethodPost, "/admin/v1/quarantine:restore", strings.NewReader(payload))
	req.Header.Set("Authorization", signAdminToken(t, "secret"))
	rr := httptest.NewRecorder()
	h.handleQuarantineRestore(rr, req)
	assertQuarantineRestoreResponse(t, rr, clean)
	if scanner.calls != 2 {
		t.Fatalf("expected a fresh restoration scan, got %d total scans", scanner.calls)
	}
	published, err := st.Exists(ctx, path)
	if err != nil || published != clean {
		t.Fatalf("published=%v, err=%v; want %v", published, err, clean)
	}
	staged, err := st.Exists(ctx, meta.StagePath)
	if err != nil || staged == clean {
		t.Fatalf("staged=%v, err=%v; want %v", staged, err, !clean)
	}
	if !clean {
		return
	}
	restoredReader, err := st.Open(ctx, path)
	if err != nil {
		t.Fatalf("open restored object: %v", err)
	}
	defer func() { _ = restoredReader.Close() }()
	buf := new(bytes.Buffer)
	if _, err := buf.ReadFrom(restoredReader); err != nil {
		t.Fatalf("read restored object: %v", err)
	}
	if buf.String() != "payload" {
		t.Fatalf("unexpected restored content %q", buf.String())
	}
}

func assertQuarantineRestoreResponse(t *testing.T, rr *httptest.ResponseRecorder, clean bool) {
	t.Helper()
	wantStatus, wantBody := http.StatusConflict, "scan verdict not clean"
	if clean {
		wantStatus, wantBody = http.StatusOK, `"scan_status":"clean"`
	}
	if rr.Code != wantStatus {
		t.Fatalf("expected %d got %d body=%s", wantStatus, rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), wantBody) {
		t.Fatalf("expected response containing %q, got %s", wantBody, rr.Body.String())
	}
}

func TestTenantCostReportEndpoint(t *testing.T) {
	verifier, _ := auth.NewJWTVerifier("secret", "", "", "")
	h := &HTTPServer{Verifier: verifier}
	req := httptest.NewRequest(http.MethodGet, "/admin/v1/cost:tenants", http.NoBody)
	req.Header.Set("Authorization", signAdminToken(t, "secret"))
	rr := httptest.NewRecorder()
	h.handleTenantCostReport(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 got %d", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), "tenants") {
		t.Fatalf("expected tenants payload got %s", rr.Body.String())
	}
}

func TestIntegrityVerifyEndpointDetectsCorruption(t *testing.T) {
	verifier, _ := auth.NewJWTVerifier("secret", "", "", "")
	st := localstorage.New(t.TempDir())
	uploads := services.NewUploadService(st, adaptersecurity.NewMalwareScannerStub(), services.UploadPolicy{RequestTimeout: time.Second})
	if _, err := uploads.Upload(context.Background(), "/tenants/acme/docs/a.txt", []byte("clean")); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if err := st.AtomicWrite(context.Background(), "/tenants/acme/docs/a.txt", bytes.NewBufferString("tampered")); err != nil {
		t.Fatalf("tamper: %v", err)
	}
	h := &HTTPServer{Verifier: verifier, Uploads: uploads}
	req := httptest.NewRequest(http.MethodPost, "/admin/v1/integrity:verify?sample_size=5", http.NoBody)
	req.Header.Set("Authorization", signAdminToken(t, "secret"))
	rr := httptest.NewRecorder()
	h.handleIntegrityVerify(rr, req)
	if rr.Code != http.StatusConflict {
		t.Fatalf("expected 409 got %d body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "checksum_mismatch") {
		t.Fatalf("expected checksum_mismatch got %s", rr.Body.String())
	}
}

func TestIntegrityVerifyEndpointHonorsFailureThreshold(t *testing.T) {
	verifier, _ := auth.NewJWTVerifier("secret", "", "", "")
	st := localstorage.New(t.TempDir())
	uploads := services.NewUploadService(st, adaptersecurity.NewMalwareScannerStub(), services.UploadPolicy{RequestTimeout: time.Second})
	if _, err := uploads.Upload(context.Background(), "/tenants/acme/docs/a.txt", []byte("clean")); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if err := st.AtomicWrite(context.Background(), "/tenants/acme/docs/a.txt", bytes.NewBufferString("tampered")); err != nil {
		t.Fatalf("tamper: %v", err)
	}
	h := &HTTPServer{Verifier: verifier, Uploads: uploads}
	req := httptest.NewRequest(http.MethodPost, "/admin/v1/integrity:verify?sample_size=5&failure_threshold=1", http.NoBody)
	req.Header.Set("Authorization", signAdminToken(t, "secret"))
	rr := httptest.NewRecorder()
	h.handleIntegrityVerify(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 got %d body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"failure_threshold":1`) {
		t.Fatalf("expected threshold in payload got %s", rr.Body.String())
	}
}

func TestIntegrityVerifyEndpointIgnorePathsFalsePositive(t *testing.T) {
	verifier, _ := auth.NewJWTVerifier("secret", "", "", "")
	st := localstorage.New(t.TempDir())
	uploads := services.NewUploadService(st, adaptersecurity.NewMalwareScannerStub(), services.UploadPolicy{RequestTimeout: time.Second})
	path := "/tenants/acme/docs/a.txt"
	if _, err := uploads.Upload(context.Background(), path, []byte("clean")); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if err := st.AtomicWrite(context.Background(), path, bytes.NewBufferString("tampered")); err != nil {
		t.Fatalf("tamper: %v", err)
	}
	h := &HTTPServer{Verifier: verifier, Uploads: uploads}
	req := httptest.NewRequest(http.MethodPost, "/admin/v1/integrity:verify?sample_size=5&ignore_paths=/tenants/acme/docs/a.txt", http.NoBody)
	req.Header.Set("Authorization", signAdminToken(t, "secret"))
	rr := httptest.NewRecorder()
	h.handleIntegrityVerify(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 got %d body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"ignored_failures":1`) {
		t.Fatalf("expected ignored failure count got %s", rr.Body.String())
	}
}

func TestGovernancePolicyUpdateEndpointEmitsBeforeAfterHashAudit(t *testing.T) {
	verifier, _ := auth.NewJWTVerifier("secret", "", "", "")
	st := localstorage.New(t.TempDir())
	uploads := services.NewUploadService(st, nil, services.UploadPolicy{RequestTimeout: time.Second})
	if err := uploads.SetGovernancePolicy(services.GovernancePolicy{Default: services.TenantGovernancePolicy{QuotaBytes: 10}, Tenants: map[string]services.TenantGovernancePolicy{}}); err != nil {
		t.Fatalf("set initial policy: %v", err)
	}
	h := &HTTPServer{Verifier: verifier, Uploads: uploads}

	req := httptest.NewRequest(http.MethodPost, "/admin/v1/governance:policy", strings.NewReader(`{"policy":{"default":{"quota_bytes":20},"tenants":{}}}`))
	req.Header.Set("Authorization", signAdminToken(t, "secret"))
	rr := httptest.NewRecorder()
	h.handleGovernancePolicyUpdate(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 got %d body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "before_hash") || !strings.Contains(rr.Body.String(), "after_hash") {
		t.Fatalf("expected hash payload got %s", rr.Body.String())
	}
	events := uploads.GovernanceEvents()
	if len(events) == 0 || events[len(events)-1].Action != "policy_update" {
		t.Fatalf("expected policy_update governance event, got %+v", events)
	}
	if !strings.Contains(events[len(events)-1].Reason, "before_hash=") || !strings.Contains(events[len(events)-1].Reason, "after_hash=") {
		t.Fatalf("expected before/after hash reason, got %+v", events[len(events)-1])
	}
}

func TestTenantEvidenceEndpointReturnsPointers(t *testing.T) {
	verifier, _ := auth.NewJWTVerifier("secret", "", "", "")
	h := &HTTPServer{Verifier: verifier}

	req := httptest.NewRequest(http.MethodGet, "/admin/tenants/acme/evidence", http.NoBody)
	req.Header.Set("Authorization", signAdminToken(t, "secret"))
	rr := httptest.NewRecorder()
	h.handleTenantEvidence(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 got %d body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "effective_policy") || !strings.Contains(rr.Body.String(), "last_review_export") {
		t.Fatalf("expected evidence pointers payload got %s", rr.Body.String())
	}
}
