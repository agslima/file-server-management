package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	scanner "github.com/agslima/file-server-management/file-engine/internal/adapters/security"
	local "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/services"
)

func TestAdminRetirementRequiresCurrentAuthorization(t *testing.T) {
	h, _, _ := pendingUploadServer(t)
	st := local.New(t.TempDir())
	svc := services.NewUploadService(st, scanner.NewMalwareScannerStub(), services.UploadPolicy{RequireCleanScan: true})
	svc.ConfigurePublicationRecovery()
	h.Uploads = svc
	const target = "/tenants/acme/docs/report.txt"
	svc.SetGovernanceSource(services.GovernancePolicy{PathHolds: []string{target}}, "mismatch")
	if !svc.CheckGovernanceDrift("alice") {
		t.Fatal("expected policy drift")
	}
	ctx := services.WithPublicationActor(t.Context(), "alice")
	m, err := svc.Upload(ctx, target, []byte("content"))
	if err != nil || !m.CleanupPending {
		t.Fatalf("setup %+v %v", m, err)
	}
	payload := fmt.Sprintf(`{"path":%q,"operation_id":%q}`, target, m.OperationID)
	call := func(method, token string, want int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "/admin/v1/upload-retirements", strings.NewReader(payload))
		r.Header.Set("Authorization", token)
		w := httptest.NewRecorder()
		h.handleUploadRetirements(w, r)
		if w.Code != want {
			t.Fatalf("%s: expected %d got %d %s", method, want, w.Code, w.Body)
		}
		return w
	}
	admin := signAdminToken(t, pendingSecret)
	call(http.MethodGet, "", http.StatusUnauthorized)
	call(http.MethodPost, signedToken(t, pendingSecret), http.StatusForbidden)
	var backlog services.RetirementBacklog
	if err := json.Unmarshal(call(http.MethodGet, admin, 200).Body.Bytes(), &backlog); err != nil || backlog.Count != 1 || backlog.Bytes != 7 {
		t.Fatalf("backlog %+v %v", backlog, err)
	}
	call(http.MethodPost, admin, http.StatusAccepted)
	svc.SetGovernanceSource(services.GovernancePolicy{Tenants: map[string]services.TenantGovernancePolicy{}}, "current")
	if svc.CheckGovernanceDrift("alice") {
		t.Fatal("unexpected policy drift")
	}
	acl := auth.NewInMemoryACLStore()
	if err := acl.SetACL(ctx, auth.ACL{Path: target, PrincipalID: "user:alice", Permissions: map[auth.Permission]bool{auth.PermWrite: false}}); err != nil {
		t.Fatal(err)
	}
	h.ACLStore = acl
	call(http.MethodPost, admin, http.StatusForbidden)
	h.ACLStore = auth.NewInMemoryACLStore()
	resolver := h.Tenants
	h.Tenants = auth.NewDenyAllTenantResolver()
	call(http.MethodPost, admin, http.StatusForbidden)
	if ok, err := st.Exists(ctx, m.StagePath); !ok || err != nil {
		t.Fatal("unauthorized removal", err)
	}
	h.Tenants = resolver
	call(http.MethodPost, admin, http.StatusOK)
	call(http.MethodPost, admin, http.StatusOK)
	if ok, err := st.Exists(ctx, m.StagePath); ok || err != nil {
		t.Fatal("stage still present", err)
	}
}
