package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	jwtgo "github.com/golang-jwt/jwt/v5"
)

func TestHTTPAuthMiddleware(t *testing.T) {
	secret := "test-secret"

	token := jwtgo.NewWithClaims(jwtgo.SigningMethodHS256, jwtgo.MapClaims{
		"sub":   "user-1",
		"roles": []string{"viewer"},
		"exp":   time.Now().Add(time.Hour).Unix(),
	})
	signed, _ := token.SignedString([]byte(secret))

	verifier, _ := NewJWTVerifier(secret, "", "", "")

	called := false
	handler := HTTPAuthMiddleware(verifier, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, ok := FromContext(r.Context())
		if !ok {
			t.Fatal("auth context not found")
		}
		if ctx.UserID != "user-1" {
			t.Fatalf("unexpected user id %s", ctx.UserID)
		}
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/test", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+signed)
	rr := httptest.NewRecorder()

	handler.ServeHTTP(rr, req)

	if !called {
		t.Fatal("handler was not called")
	}
	if rr.Code != 200 {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
}

func TestRoutePolicyGatewayRequiresBearer(t *testing.T) {
	verifier, err := NewJWTVerifier("test-secret", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	handler := HTTPAuthMiddleware(verifier, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Fatal("unverified gateway request dispatched")
	}))
	for _, bearer := range []string{"", "Bearer invalid"} {
		req := httptest.NewRequest(http.MethodGet, "/v1/tasks/id", http.NoBody)
		req.Header.Set("Authorization", bearer)
		req.Header.Set("X-Tenant-Id", "acme")
		req.Header.Set("X-User-Id", "alice")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401, got %d", rec.Code)
		}
	}
}
