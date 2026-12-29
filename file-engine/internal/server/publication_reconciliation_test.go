package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"

	scanner "github.com/agslima/file-server-management/file-engine/internal/adapters/security"
	local "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/app/tasks"
	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
	"github.com/agslima/file-server-management/file-engine/internal/services"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

type (
	confirmationFailure struct{ *local.LocalStorage }
	rejectConfirmation  struct{ storage.Receipts }
)

func (s confirmationFailure) WithReceipts(ctx context.Context, fn func(storage.Receipts) error) error {
	return s.LocalStorage.WithReceipts(ctx, func(j storage.Receipts) error { return fn(rejectConfirmation{j}) })
}

func (j rejectConfirmation) Replace(key string, data []byte) error {
	var r struct{ PublishedAt time.Time }
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	if !r.PublishedAt.IsZero() {
		return errors.New("confirmation unavailable")
	}
	return j.Receipts.Replace(key, data)
}

func TestAdminPublicationReconciliation(t *testing.T) {
	h, _, _ := pendingUploadServer(t)
	st := local.New(t.TempDir())
	const target = "/tenants/acme/docs/report.txt"
	build := func(store storage.Storage) *services.UploadService {
		s := services.NewUploadService(store, scanner.NewMalwareScannerStub(), services.UploadPolicy{RequireCleanScan: true})
		s.ConfigurePublicationRecovery()
		return s
	}
	h.Uploads = build(confirmationFailure{st})
	r := httptest.NewRequest(http.MethodPost, "/v1/upload?path="+target, strings.NewReader("payload"))
	r.Header.Set("Authorization", signedToken(t, pendingSecret))
	r.Header.Set(headerIdempotencyKey, "reconcile-test")
	w := httptest.NewRecorder()
	h.handleUpload(w, r)
	if w.Code != http.StatusAccepted {
		t.Fatalf("publication: %d %s", w.Code, w.Body)
	}
	h.Uploads = build(st)
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	defer log.SetFlags(log.Flags())
	log.SetOutput(&logs)
	log.SetFlags(0)
	h.UploadAuditor = tasks.NewDualLayerAuditEmitter(logger.New("info"), nil, "")
	router := h.Routes(runtime.NewServeMux())
	admin := signAdminToken(t, pendingSecret)
	call := func(token, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(http.MethodPatch, "/admin/v1/upload-retirements", strings.NewReader(body))
		r.Header.Set("Authorization", token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("want %d got %d %s", want, w.Code, w.Body)
		}
		return w.Body.String()
	}
	inspect := fmt.Sprintf(`{"action":"inspect","path":%q}`, target)
	call("", inspect, http.StatusUnauthorized)
	call(signedToken(t, pendingSecret), inspect, http.StatusForbidden)
	emitter := h.UploadAuditor
	h.UploadAuditor = nil
	call(admin, inspect, http.StatusServiceUnavailable)
	h.UploadAuditor = emitter
	call(admin, inspect+"{}", http.StatusBadRequest)
	call(admin, `{"action":"confirm","path":"/tenants/acme/doc","operation_id":"x","stage":"other"}`, http.StatusBadRequest)
	var list struct {
		IDs []string `json:"operation_ids"`
	}
	if err := json.Unmarshal([]byte(call(admin, inspect, http.StatusOK)), &list); err != nil || len(list.IDs) != 1 {
		t.Fatalf("inventory: %+v %v", list, err)
	}
	confirm := fmt.Sprintf(`{"path":%q,"operation_id":%q,"action":"confirm"}`, target, list.IDs[0])
	resolver := h.Tenants
	h.Tenants = auth.NewDenyAllTenantResolver()
	call(admin, confirm, http.StatusForbidden)
	h.Tenants = resolver
	acl := auth.NewInMemoryACLStore()
	if err := acl.SetACL(t.Context(), auth.ACL{Path: target, PrincipalID: "user:alice", Permissions: map[auth.Permission]bool{auth.PermWrite: false}}); err != nil {
		t.Fatal(err)
	}
	original := h.ACLStore
	h.ACLStore = acl
	call(admin, confirm, http.StatusForbidden)
	h.ACLStore = original
	call(admin, strings.Replace(confirm, target, target+".other", 1), http.StatusConflict)
	call(admin, strings.Replace(confirm, "confirm", "close_unpublished", 1), http.StatusConflict)
	var result services.ReconciliationResult
	if err := json.Unmarshal([]byte(call(admin, confirm, http.StatusOK)), &result); err != nil || result.Resolution != services.ConfirmedPublication || !result.CleanupPending {
		t.Fatalf("confirmation: %+v %v", result, err)
	}
	checkReconciliationLogs(t, &logs, []string{"success", "blocked", "blocked", "cleanup_pending"})
	meta, err := h.Uploads.RetryRetirement(t.Context(), "alice", target, result.Operation)
	if err != nil || meta.CleanupPending {
		t.Fatalf("retirement: %+v %v", meta, err)
	}
}

func checkReconciliationLogs(t *testing.T, logs *bytes.Buffer, want []string) {
	t.Helper()
	var got []string
	decoder := json.NewDecoder(logs)
	for decoder.More() {
		var record struct {
			Event    string            `json:"event"`
			Metadata map[string]string `json:"metadata"`
		}
		if err := decoder.Decode(&record); err != nil {
			t.Fatal(err)
		}
		if record.Event == "upload.reconciliation" {
			got = append(got, record.Metadata["outcome"])
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("reconciliation outcomes %q, want %q", got, want)
	}
}

func TestAdminDurableStageRecovery(t *testing.T) {
	h, _, audit := pendingUploadServer(t)
	st := local.New(t.TempDir())
	restart := func() {
		h.Uploads = services.NewUploadService(st, failScanner{}, services.UploadPolicy{RequireCleanScan: true, ScanRetryAttempts: 1})
		h.Uploads.ConfigurePublicationRecovery()
	}
	restart()
	const target = "/tenants/acme/docs/interrupted"
	m, err := h.Uploads.Upload(t.Context(), target, []byte("payload"))
	if err == nil || m.StagePath == "" {
		t.Fatal("expected quarantine")
	}
	restart()
	router := h.Routes(runtime.NewServeMux())
	admin := signAdminToken(t, pendingSecret)
	call := func(token, body string, status int) string {
		t.Helper()
		return checkAdminRequest(t, router.ServeHTTP, http.MethodPatch, "/admin/v1/upload-retirements", token, body, status).Body.String()
	}
	inspect := fmt.Sprintf(`{"action":"inspect_stages","path":%q}`, target)
	usage := fmt.Sprintf(`{"action":"stage_usage","path":%q}`, target)
	call(signedToken(t, pendingSecret), usage, http.StatusForbidden)
	if got := call(admin, usage, http.StatusOK); !strings.Contains(got, `"tenant_bytes":7`) || strings.Contains(got, m.OperationID) {
		t.Fatal(got)
	}
	abandon := fmt.Sprintf(`{"action":"abandon_stage","path":%q,"operation_id":%q}`, target, m.OperationID)
	rebind := strings.Replace(abandon, "abandon_stage", "rebind_stage_policy", 1)
	call(admin, fmt.Sprintf(`{"action":"rebind_stage_policy","path":%q}`, target), http.StatusBadRequest)
	call(admin, rebind, http.StatusConflict)
	call(signedToken(t, pendingSecret), inspect, http.StatusForbidden)
	tenants := h.Tenants
	h.Tenants = auth.NewDenyAllTenantResolver()
	call(admin, usage, http.StatusForbidden)
	call(admin, abandon, http.StatusForbidden)
	h.Tenants = tenants
	call(admin, strings.Replace(abandon, target, target+".other", 1), http.StatusConflict)
	call(admin, strings.Replace(abandon, m.OperationID, "../other", 1), http.StatusConflict)
	if got := call(admin, inspect, http.StatusOK); !strings.Contains(got, m.OperationID) || !strings.Contains(got, "pending") {
		t.Fatal(got)
	}
	for range 2 {
		call(admin, abandon, http.StatusOK)
	}
	emitter := h.UploadAuditor
	h.UploadAuditor = nil
	call(admin, rebind, http.StatusServiceUnavailable)
	h.UploadAuditor = emitter
	before := len(audit.events)
	var result struct {
		Operation string `json:"operation_id"`
		Status    string `json:"status"`
	}
	if err := json.Unmarshal([]byte(call(admin, rebind, http.StatusOK)), &result); err != nil || result.Operation != m.OperationID || result.Status != "rebound" {
		t.Fatalf("unexpected rebind response: %+v, %v", result, err)
	}
	if len(audit.events) != before+1 || audit.events[before] != "upload.reconciliation" {
		t.Fatal("missing rebind event")
	}
	restart()
	if got := call(admin, inspect, http.StatusOK); !strings.Contains(got, "abandoned") {
		t.Fatal(got)
	}
	if len(audit.events) == 0 || audit.events[len(audit.events)-1] != "upload.reconciliation" {
		t.Fatal("missing audit")
	}
	if ok, err := st.Exists(t.Context(), m.StagePath); err != nil || !ok {
		t.Fatal("decision removed stage", err)
	}
}

func TestAdminPublicationReconciliationDenials(t *testing.T) {
	const target = "/tenants/acme/docs/report.txt"
	for _, action := range []string{"inspect", "inspect_stages", "stage_usage", "confirm", "close_unpublished", "retire_unpublished", "abandon_stage", "rebind_stage_policy"} {
		t.Run(action, func(t *testing.T) {
			h, _, audit := pendingUploadServer(t)
			router := h.Routes(runtime.NewServeMux())
			op := ""
			if action != "inspect" && action != "inspect_stages" && action != "stage_usage" {
				op = "untrusted-id"
			}
			body := fmt.Sprintf(`{"action":%q,"path":%q,"operation_id":%q}`, action, target, op)
			check := func(token string, want int) {
				t.Helper()
				checkAdminRequest(t, router.ServeHTTP, http.MethodPatch, "/admin/v1/upload-retirements", token, body, want)
			}
			check("", http.StatusUnauthorized)
			check(signedToken(t, pendingSecret), http.StatusForbidden)
			admin := signAdminToken(t, pendingSecret)
			tenants := h.Tenants
			h.Tenants = auth.NewDenyAllTenantResolver()
			check(admin, http.StatusForbidden)
			h.Tenants = tenants
			acl := auth.NewInMemoryACLStore()
			if err := acl.SetACL(t.Context(), auth.ACL{Path: target, PrincipalID: "user:alice", Permissions: map[auth.Permission]bool{auth.PermWrite: false}}); err != nil {
				t.Fatal(err)
			}
			h.ACLStore = acl
			check(admin, http.StatusForbidden)
			for _, event := range audit.events {
				if event == "upload.reconciliation" {
					t.Fatal("denied request reached reconciliation")
				}
			}
		})
	}
}
