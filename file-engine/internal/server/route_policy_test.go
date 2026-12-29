package server

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/grpc-ecosystem/grpc-gateway/v2/runtime"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/proto"

	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/services"
	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

func TestRoutePolicyHTTPInventory(t *testing.T) {
	const secret = "test-secret"
	verifier, err := auth.NewJWTVerifier(secret, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	viewer := signedToken(t, secret)
	h := NewHTTPServer("", "", nil, HTTPAuthorization{
		Verifier: verifier, ACLStore: auth.NewInMemoryACLStore(), Tenants: auth.NewDenyAllTenantResolver(),
	}, &fakeStorage{}, &services.UploadService{})
	router := h.Routes(runtime.NewServeMux())
	want := map[string]routeClass{}
	for _, tc := range []struct {
		method, path string
		class        routeClass
	}{
		{"GET", "/metrics", publicRoute},
		{"GET", "/healthz", publicRoute},
		{"GET", "/readyz", publicRoute},
		{"GET", "/v1/objects:download", tenantRoute},
		{"POST", "/v1/objects:upload", tenantRoute},
		{"POST", "/v1/uploads:initiate", tenantRoute},
		{"PUT", "/v1/uploads/id:chunk", tenantRoute},
		{"POST", "/v1/uploads/id:complete", tenantRoute},
		{"POST", "/v1/uploads/complete", tenantRoute},
		{"POST", "/admin/v1/tenants", adminRoute},
		{"POST", "/admin/v1/users", adminRoute},
		{"POST", "/admin/v1/memberships", adminRoute},
		{"DELETE", "/admin/v1/memberships", adminRoute},
		{"POST", "/admin/v1/roles", adminRoute},
		{"GET", "/admin/v1/access-review", adminRoute},
		{"GET", "/admin/v1/scan-dlq", adminRoute},
		{"POST", "/admin/v1/scan-dlq", adminRoute},
		{"DELETE", "/admin/v1/scan-dlq", adminRoute},
		{"GET", "/admin/v1/upload-retirements", adminRoute},
		{"POST", "/admin/v1/upload-retirements", adminRoute},
		{"PATCH", "/admin/v1/upload-retirements", adminRoute},
		{"POST", "/admin/v1/quarantine:cleanup", adminRoute},
		{"POST", "/admin/v1/quarantine:restore", adminRoute},
		{"POST", "/admin/v1/lifecycle:cleanup", adminRoute},
		{"POST", "/admin/v1/governance:delete", adminRoute},
		{"POST", "/v1/objects:move", adminRoute},
		{"POST", "/v1/objects:delete", adminRoute},
		{"GET", "/admin/v1/governance:effective", adminRoute},
		{"POST", "/admin/v1/governance:drift-check", adminRoute},
		{"POST", "/admin/v1/governance:policy", adminRoute},
		{"GET", "/admin/tenants/acme/evidence", adminRoute},
		{"GET", "/admin/v1/cost:tenants", adminRoute},
		{"POST", "/admin/v1/integrity:verify", adminRoute},
	} {
		pattern := tc.path
		if strings.HasPrefix(pattern, "/admin/tenants/") {
			pattern = "/admin/tenants/"
		} else if strings.HasPrefix(pattern, "/v1/uploads/id:") {
			pattern = "/v1/uploads/"
		}
		want[pattern] = tc.class
		check := func(bearer string, code int) {
			req := httptest.NewRequest(tc.method, tc.path+"?path=/tenants/acme/report", strings.NewReader(`{"path":"/tenants/acme/report"}`))
			req.Header.Set("Authorization", bearer)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != code {
				t.Errorf("%s %s: got %d, want %d", tc.method, tc.path, rec.Code, code)
			}
		}
		if tc.class == publicRoute {
			check("", http.StatusOK)
			continue
		}
		check("", http.StatusUnauthorized)
		if tc.class == adminRoute {
			check(viewer, http.StatusForbidden)
		}
	}
	if got := h.directRoutes().classes; !maps.Equal(got, want) {
		t.Fatalf("registered classifications %v, reviewed inventory %v", got, want)
	}
}

func TestRoutePolicyRegistrationRejectsUnknown(t *testing.T) {
	for _, class := range []routeClass{0, 255, publicRoute} {
		root := (&HTTPServer{}).directRoutes()
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("accepted class %d for unreviewed route", class)
				}
			}()
			root.HandleFunc("/v1/unclassified", class, http.NotFound)
		}()
	}
}

func TestRoutePolicyGatewayDescriptors(t *testing.T) {
	service := pb.File_fileengine_proto.Services().ByName("FileEngine")
	methods := service.Methods()
	got := make(map[string]string)
	for n := 0; n < methods.Len(); n++ {
		method := methods.Get(n)
		if !proto.HasExtension(method.Options(), annotations.E_Http) {
			continue
		}
		rule := proto.GetExtension(method.Options(), annotations.E_Http).(*annotations.HttpRule)
		if len(rule.GetAdditionalBindings()) != 0 {
			t.Fatalf("review additional HTTP bindings for %s", method.FullName())
		}
		var pattern string
		switch {
		case rule.GetGet() != "":
			pattern = "GET " + rule.GetGet()
		case rule.GetPost() != "":
			pattern = "POST " + rule.GetPost()
		default:
			t.Fatalf("unclassified verb for %s", method.FullName())
		}
		if _, exists := got[pattern]; exists {
			t.Fatalf("duplicate gateway binding %s", pattern)
		}
		got[pattern] = "/" + string(service.FullName()) + "/" + string(method.Name())
	}
	if !maps.Equal(got, gatewayRPC) {
		t.Fatalf("proto bindings %v, approved bindings %v", got, gatewayRPC)
	}
}

func TestRoutePolicyGatewayPathParameters(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("GET /folders/{folder_id}/files/{file_id}", guardGatewayDispatch(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))
	for _, tc := range []struct {
		target string
		want   int
	}{
		{"/folders/a%2Fb/files/c", http.StatusNotFound},
		{"/folders/a/files/b%2fc", http.StatusNotFound},
		{"/folders/a/files/b?path=c%2Fd", http.StatusNoContent},
		{"/folders/a/files/b%252Fc", http.StatusNoContent},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.target, http.NoBody))
		if rec.Code != tc.want {
			t.Errorf("%s returned %d, want %d", tc.target, rec.Code, tc.want)
		}
	}
}

func TestRoutePolicyGatewayDispatch(t *testing.T) {
	const secret = "test-secret"
	verifier, err := auth.NewJWTVerifier(secret, "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	gateway := runtime.NewServeMux()
	calls := 0
	for _, pattern := range []string{"POST /v1/folders", "GET /v1/tasks/{task_id}", "GET /v1/unclassified", "POST /v1/tasks/{task_id}"} {
		method, path, _ := strings.Cut(pattern, " ")
		if err := gateway.HandlePath(method, path, func(w http.ResponseWriter, _ *http.Request, _ map[string]string) {
			calls++
			w.WriteHeader(http.StatusNoContent)
		}); err != nil {
			t.Fatal(err)
		}
	}
	router := (&HTTPServer{Verifier: verifier}).Routes(gateway)
	for _, target := range []string{"/v1/tasks/a%2Fb", "/v1/tasks/a%2fb", "/v1/tasks/id"} {
		req := httptest.NewRequest(http.MethodGet, target, http.NoBody)
		req.Header.Set("Authorization", signedToken(t, secret))
		if target == "/v1/tasks/id" {
			req.Header.Set("X-HTTP-Method-Override", "POST")
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound || calls != 0 {
			t.Fatalf("ambiguous gateway request: status %d, dispatches %d", rec.Code, calls)
		}
	}
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/v1/unclassified", 404},
		{"POST", "/v1/tasks/id", 405},
		{"GET", "/v1/tasks/id", 204},
		{"POST", "/v1/folders", 204},
	} {
		for _, signed := range []bool{false, true} {
			calls = 0
			req := httptest.NewRequest(tc.method, tc.path, http.NoBody)
			want := tc.want
			if signed {
				req.Header.Set("Authorization", signedToken(t, secret))
			} else if want == 204 {
				want = 401
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != want || (calls == 1) != (want == 204) || calls > 1 {
				t.Fatalf("%s %s signed=%v: status %d, dispatches %d", tc.method, tc.path, signed, rec.Code, calls)
			}
		}
	}
}
