package server

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	jwtgo "github.com/golang-jwt/jwt/v5"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"

	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

type fakeStorage struct {
	openedPath string
	opens      int
}

func (f *fakeStorage) CreateFolder(context.Context, string) error           { return nil }
func (f *fakeStorage) AtomicWrite(context.Context, string, io.Reader) error { return nil }
func (f *fakeStorage) Move(context.Context, string, string) error           { return nil }
func (f *fakeStorage) Delete(context.Context, string) error                 { return nil }
func (f *fakeStorage) Exists(context.Context, string) (bool, error)         { return false, nil }

func (f *fakeStorage) List(context.Context, string) ([]storage.ObjectInfo, error) { return nil, nil }

func (f *fakeStorage) Open(_ context.Context, path string) (io.ReadCloser, error) {
	f.opens++
	f.openedPath = path
	if path == "/tenants/acme/missing" {
		return nil, fs.ErrNotExist
	}
	return io.NopCloser(bytes.NewBufferString("ok")), nil
}

func signedToken(t *testing.T, secret string) string {
	t.Helper()
	tk := jwtgo.NewWithClaims(jwtgo.SigningMethodHS256, jwtgo.MapClaims{
		"sub":   "alice",
		"roles": []string{"viewer"},
		"exp":   time.Now().Add(time.Hour).Unix(),
	})
	signed, err := tk.SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return "Bearer " + signed
}

func TestHandleDownloadNormalizesPath(t *testing.T) {
	secret := "test-secret"
	verifier, err := auth.NewJWTVerifier(secret, "", "", "")
	if err != nil {
		t.Fatalf("new verifier: %v", err)
	}
	acl := auth.NewInMemoryACLStore()
	_ = acl.SetACL(t.Context(), auth.ACL{Path: "/tenants/acme", PrincipalID: "role:viewer", Permissions: map[auth.Permission]bool{auth.PermRead: true}})
	st := &fakeStorage{}
	h := &HTTPServer{Verifier: verifier, ACLStore: acl, Storage: st, Tenants: auth.NewInMemoryTenantResolver(map[string][]string{"alice": {"acme"}})}

	req := httptest.NewRequest(http.MethodGet, "/v1/objects:download?path=\\tenants\\acme\\docs\\q1.txt", http.NoBody)
	req.Header.Set("Authorization", signedToken(t, secret))
	rr := httptest.NewRecorder()

	h.handleDownload(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	if st.openedPath != "/tenants/acme/docs/q1.txt" {
		t.Fatalf("expected normalized storage path, got %q", st.openedPath)
	}
	h.Tenants = auth.NewDenyAllTenantResolver()
	rr = httptest.NewRecorder()
	h.handleDownload(rr, req)
	if rr.Code != http.StatusForbidden || st.opens != 1 {
		t.Fatalf("after revocation: status %d, total opens %d", rr.Code, st.opens)
	}
}

func TestHandleDownloadRejectsTraversal(t *testing.T) {
	secret := "test-secret"
	verifier, _ := auth.NewJWTVerifier(secret, "", "", "")
	h := &HTTPServer{Verifier: verifier, ACLStore: auth.NewInMemoryACLStore(), Storage: &fakeStorage{}}

	req := httptest.NewRequest(http.MethodGet, "/v1/objects:download?path=/tenants/acme/../secrets", http.NoBody)
	req.Header.Set("Authorization", signedToken(t, secret))
	rr := httptest.NewRecorder()

	h.handleDownload(rr, req)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rr.Code)
	}
}

type downloadACLFailure struct{ auth.ACLStore }

func (downloadACLFailure) GetACLs(context.Context, string) ([]auth.ACL, error) {
	return nil, context.DeadlineExceeded
}

func TestHandleDownloadMembership(t *testing.T) {
	const secret = "test-secret"
	verifier, err := auth.NewJWTVerifier(secret, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	token := signedToken(t, secret)
	member := auth.NewInMemoryTenantResolver(map[string][]string{"alice": {"acme"}})
	acl := auth.NewInMemoryACLStore()
	if err := acl.SetACL(t.Context(), auth.ACL{
		Path: "/tenants/acme/private", PrincipalID: "user:alice",
		Permissions: map[auth.Permission]bool{auth.PermRead: false},
	}); err != nil {
		t.Fatal(err)
	}

	const target = "/tenants/acme/docs/report"
	for _, tc := range []struct {
		name, bearer, path string
		tenants            auth.TenantResolver
		store              auth.ACLStore
		status, opens      int
	}{
		{"missing bearer", "", target, member, acl, 401, 0},
		{"invalid bearer", "Bearer invalid", target, member, acl, 401, 0},
		{"outside tenants", token, "/docs/report", member, acl, 400, 0},
		{"missing tenant", token, "/tenants/", member, acl, 400, 0},
		{"traversal", token, "/tenants/acme/../beta/file", member, acl, 400, 0},
		{"viewer outside membership", token, "/tenants/beta/report", member, acl, 403, 0},
		{"missing resolver", token, target, nil, acl, 503, 0},
		{"resolver failure", token, target, auth.NewPostgresTenantResolver(nil), acl, 503, 0},
		{"user deny overrides viewer", token, "/tenants/acme/private/report", member, acl, 403, 0},
		{"ACL failure", token, target, member, downloadACLFailure{acl}, 403, 0},
		{"authorized missing", token, "/tenants/acme/missing", member, acl, 404, 1},
		{"authorized viewer", token, target, member, acl, 200, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &fakeStorage{}
			h := &HTTPServer{Verifier: verifier, ACLStore: tc.store, Storage: st, Tenants: tc.tenants}
			router := h.routes(runtime.NewServeMux())
			req := httptest.NewRequest(http.MethodGet, "/v1/objects:download?path="+url.QueryEscape(tc.path), http.NoBody)
			req.Header.Set("Authorization", tc.bearer)
			req.Header.Set("X-Tenant-Id", "acme")
			req.Header.Set("X-Request-Id", "download-test")
			rr := httptest.NewRecorder()
			router.ServeHTTP(rr, req)
			if rr.Code != tc.status || st.opens != tc.opens {
				t.Fatalf("status/opens = %d/%d, want %d/%d", rr.Code, st.opens, tc.status, tc.opens)
			}
			if rr.Header().Get("X-Request-Id") != "download-test" {
				t.Fatal("missing request correlation")
			}
			if tc.opens == 0 && bytes.Contains(rr.Body.Bytes(), []byte("ok")) {
				t.Fatal("denied response contained object bytes")
			}
			if tc.status == http.StatusOK && (st.openedPath != target || rr.Body.String() != "ok") {
				t.Fatalf("unexpected download %q from %q", rr.Body.String(), st.openedPath)
			}
		})
	}
}
