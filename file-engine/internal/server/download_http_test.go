package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"testing/iotest"
	"time"

	jwtgo "github.com/golang-jwt/jwt/v5"
	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"

	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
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

func TestHandleDownloadMembershipLogging(t *testing.T) {
	const secret = "test-secret"
	verifier, err := auth.NewJWTVerifier(secret, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/objects:download?path=/tenants/acme/private/report", http.NoBody)
	req.Header.Set("Authorization", signedToken(t, secret))
	req.Header.Set("X-Tenant-Id", "untrusted")
	req.Header.Set("X-Request-Id", "download-test")
	var logs bytes.Buffer
	defer log.SetOutput(log.Writer())
	defer log.SetFlags(log.Flags())
	log.SetOutput(&logs)
	log.SetFlags(0)
	for _, tc := range []struct {
		resolver auth.TenantResolver
		reason   string
	}{
		{nil, "resolver_missing"},
		{auth.NewPostgresTenantResolver(nil), "lookup_failed"},
	} {
		logs.Reset()
		h := &HTTPServer{Log: logger.New("info"), Verifier: verifier, Tenants: tc.resolver}
		rr := httptest.NewRecorder()
		h.handleDownload(rr, req)
		if rr.Code != http.StatusServiceUnavailable || rr.Body.String() != "tenant resolution unavailable\n" {
			t.Fatalf("unexpected response for %s", tc.reason)
		}
		var event map[string]string
		if err := json.Unmarshal(logs.Bytes(), &event); err != nil {
			t.Fatal(err)
		}
		if event["message"] != "download.tenant_resolution_failed" || event["level"] != "error" ||
			event["tenant_id"] != "acme" || event["actor_id"] != "alice" ||
			event["correlation_id"] != "download-test" || event["reason"] != tc.reason {
			t.Fatalf("incorrect download event for %s", tc.reason)
		}
		for _, sensitive := range []string{"Bearer ", "/private/report", "postgres tenant resolver not configured"} {
			if bytes.Contains(logs.Bytes(), []byte(sensitive)) {
				t.Fatal("download log exposed sensitive context")
			}
		}
	}
}

type downloadMembershipCase struct {
	name, bearer, path string
	tenants            auth.TenantResolver
	store              auth.ACLStore
	status, opens      int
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
	for _, tc := range []downloadMembershipCase{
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
			h := NewHTTPServer("", "", nil, HTTPAuthorization{
				Verifier: verifier, ACLStore: tc.store, Tenants: tc.tenants,
			}, st, nil)
			events := make(downloadEvents, 4)
			h.DownloadAuditor = events
			router := h.Routes(runtime.NewServeMux())
			req := httptest.NewRequest(http.MethodGet, "/v1/objects:download?path="+url.QueryEscape(tc.path), http.NoBody)
			req.Header.Set("Authorization", tc.bearer)
			req.Header.Set("X-Tenant-Id", "acme")
			req.Header.Set("X-Request-Id", "download-test")
			rr := httptest.NewRecorder()
			router.ServeHTTP(rr, req)
			tc.check(t, rr, st, events)
		})
	}
}

func (tc downloadMembershipCase) check(t *testing.T, rr *httptest.ResponseRecorder, st *fakeStorage, events downloadEvents) {
	t.Helper()
	result := "denied"
	switch tc.status {
	case http.StatusOK:
		result = "success"
	case http.StatusNotFound, http.StatusServiceUnavailable:
		result = "failed"
	}
	events.check(t, "download-test", result, tc.opens == 1)
	if rr.Code != tc.status || st.opens != tc.opens {
		t.Fatalf("status/opens = %d/%d, want %d/%d", rr.Code, st.opens, tc.status, tc.opens)
	}
	if rr.Header().Get("X-Request-Id") != "download-test" {
		t.Fatal("missing request correlation")
	}
	if tc.opens == 0 && bytes.Contains(rr.Body.Bytes(), []byte("ok")) {
		t.Fatal("denied response contained object bytes")
	}
	if tc.status == http.StatusOK && (st.openedPath != tc.path || rr.Body.String() != "ok") {
		t.Fatalf("unexpected download %q from %q", rr.Body.String(), st.openedPath)
	}
}

type failingDownloadStorage struct {
	*fakeStorage
	payload []byte
}

func (s failingDownloadStorage) Open(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(io.MultiReader(bytes.NewReader(s.payload), iotest.ErrReader(io.ErrUnexpectedEOF))), nil
}

func TestHandleDownloadMembershipStreamFailure(t *testing.T) {
	const secret = "test-secret"
	verifier, err := auth.NewJWTVerifier(secret, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	resolver := auth.NewInMemoryTenantResolver(map[string][]string{"alice": {"acme"}})
	for _, size := range []int{0, 64 << 10} {
		st := failingDownloadStorage{&fakeStorage{}, bytes.Repeat([]byte("x"), size)}
		h := NewHTTPServer("", "", logger.New("info"), HTTPAuthorization{
			Verifier: verifier, ACLStore: auth.NewInMemoryACLStore(), Tenants: resolver,
		}, st, nil)
		events := make(downloadEvents, 4)
		h.DownloadAuditor = events
		srv := httptest.NewServer(h.Routes(runtime.NewServeMux()))
		t.Cleanup(srv.Close)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/v1/objects:download?path=/tenants/acme/report", http.NoBody)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", signedToken(t, secret))
		req.Header.Set("X-Request-Id", "download-stream")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		events.check(t, "download-stream", "failed", true)
		if size == 0 {
			if resp.StatusCode != http.StatusInternalServerError || readErr != nil || string(body) != "download failed\n" {
				t.Fatalf("before streaming: status %d, body %q, error %v", resp.StatusCode, body, readErr)
			}
		} else if resp.StatusCode != http.StatusOK || len(body) == 0 || !errors.Is(readErr, io.ErrUnexpectedEOF) {
			t.Fatalf("after streaming: status %d, bytes %d, error %v", resp.StatusCode, len(body), readErr)
		}
	}
}

type downloadEvent struct {
	name, id string
	meta     map[string]string
	bounded  bool
}

type downloadEvents chan downloadEvent

func (events downloadEvents) EmitTaskEvent(ctx context.Context, event, _, id, _ string, extra ...map[string]string) {
	_, bounded := ctx.Deadline()
	events <- downloadEvent{event, id, extra[0], bounded && ctx.Err() == nil}
}

func (events downloadEvents) check(t *testing.T, id, result string, attempted bool) {
	t.Helper()
	timeout := time.After(2 * time.Second)
	next := func(phase string) downloadEvent {
		t.Helper()
		select {
		case event := <-events:
			return event
		case <-timeout:
			t.Fatalf("timed out waiting for %s audit event for %s", phase, id)
			return downloadEvent{}
		}
	}
	if attempted {
		if e := next("attempt"); e.name != "object.read" || e.meta["result"] != "attempt" || e.id != id {
			t.Fatalf("unexpected attempt: %+v", e)
		}
	}
	e := next("terminal")
	name := "object.download"
	if result != "success" {
		name += "." + result
	}
	if !e.bounded || e.name != name || e.id != id || e.meta["result"] != result || e.meta["transport"] != "http" {
		t.Fatalf("unexpected terminal event: %+v", e)
	}
	if !attempted && e.meta["tenant_id"] != "" {
		t.Fatal("unverified tenant attributed to rejection")
	}
	if attempted && (e.meta["actor_id"] != "alice" || e.meta["tenant_id"] != "acme") {
		t.Fatalf("missing attribution: %+v", e)
	}
	select {
	case extra := <-events:
		t.Fatalf("unexpected extra audit event: %+v", extra)
	default:
	}
}
