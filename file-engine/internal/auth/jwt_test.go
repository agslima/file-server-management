package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	jwtgo "github.com/golang-jwt/jwt/v5"
)

func TestJWTToAuthContext(t *testing.T) {
	secret := "test-secret"

	token := jwtgo.NewWithClaims(jwtgo.SigningMethodHS256, jwtgo.MapClaims{
		"sub":    "user-42",
		"email":  "user42@example.com",
		"groups": []string{"finance", "ops"},
		"roles":  []string{"admin", "editor"},
		"exp":    time.Now().Add(time.Hour).Unix(),
	})

	signed, err := token.SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}

	verifier, err := NewJWTVerifier(secret, "", "", "")
	if err != nil {
		t.Fatalf("new verifier: %v", err)
	}

	authCtx, err := verifier.ParseAuthContext("Bearer " + signed)
	if err != nil {
		t.Fatalf("parse auth context: %v", err)
	}

	if authCtx.UserID != "user-42" {
		t.Fatalf("expected user-42, got %s", authCtx.UserID)
	}

	if len(authCtx.Roles) != 2 {
		t.Fatalf("expected 2 roles, got %d", len(authCtx.Roles))
	}
	if authCtx.EffectiveActorID() != "user-42" || authCtx.Email != "user42@example.com" || len(authCtx.Groups) != 2 {
		t.Fatalf("unexpected normalized identity: %+v", authCtx)
	}
}

func TestJWTActorIDClaimOverride(t *testing.T) {
	secret := "test-secret"
	token := jwtgo.NewWithClaims(jwtgo.SigningMethodHS256, jwtgo.MapClaims{
		"sub":      "sub-1",
		"actor_id": "person-77",
		"roles":    []string{"viewer"},
		"exp":      time.Now().Add(time.Hour).Unix(),
	})
	signed, _ := token.SignedString([]byte(secret))

	verifier, err := NewJWTVerifierWithOIDC(secret, "", "", "", "", "actor_id")
	if err != nil {
		t.Fatalf("new verifier: %v", err)
	}
	authCtx, err := verifier.ParseAuthContext("Bearer " + signed)
	if err != nil {
		t.Fatalf("parse auth context: %v", err)
	}
	if authCtx.EffectiveActorID() != "person-77" {
		t.Fatalf("expected actor override, got %+v", authCtx)
	}
}

func TestJWTNormalizesKeycloakStyleRoles(t *testing.T) {
	secret := "test-secret"
	token := jwtgo.NewWithClaims(jwtgo.SigningMethodHS256, jwtgo.MapClaims{
		"sub": "sub-1",
		"realm_access": map[string]any{
			"roles": []string{"admin", "viewer"},
		},
		"resource_access": map[string]any{
			"file-engine-dev": map[string]any{"roles": []string{"iam-admin"}},
		},
		"exp": time.Now().Add(time.Hour).Unix(),
	})
	signed, _ := token.SignedString([]byte(secret))

	verifier, err := NewJWTVerifier(secret, "", "", "")
	if err != nil {
		t.Fatalf("new verifier: %v", err)
	}
	authCtx, err := verifier.ParseAuthContext("Bearer " + signed)
	if err != nil {
		t.Fatalf("parse auth context: %v", err)
	}
	if len(authCtx.Roles) < 3 {
		t.Fatalf("expected merged roles, got %+v", authCtx.Roles)
	}
}

func TestJWTIssuerValidation(t *testing.T) {
	const secret = "test-secret"
	const issuer = "https://issuer.example"
	for _, tc := range []struct {
		name, configured, claimed string
		reject                    bool
	}{
		{"matching issuer", issuer, issuer, false},
		{"wrong issuer", issuer, "https://other.example", true},
		{"missing issuer", issuer, "", true},
		{"unconfigured issuer", "", issuer, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			verifier, err := NewJWTVerifier(secret, "", tc.configured, "")
			if err != nil {
				t.Fatal(err)
			}
			claims := jwtgo.RegisteredClaims{Subject: "user-42", Issuer: tc.claimed}
			token, err := jwtgo.NewWithClaims(jwtgo.SigningMethodHS256, claims).SignedString([]byte(secret))
			if err != nil {
				t.Fatal(err)
			}
			ctx, err := verifier.ParseAuthContext("Bearer " + token)
			if tc.reject {
				if err == nil || err.Error() != "invalid issuer" || ctx.UserID != "" {
					t.Fatalf("expected issuer rejection without identity, got user %q, err %v", ctx.UserID, err)
				}
				return
			}
			if err != nil || ctx.UserID != claims.Subject {
				t.Fatalf("expected authenticated subject, got user %q, err %v", ctx.UserID, err)
			}
		})
	}
}

func TestJWTVerifierConfiguration(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	publicKey := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	for _, tc := range []struct {
		name, secret, pem, endpoint string
		wantRequests                int32
		wantErr                     bool
	}{
		{"no verification source", "", "", "", 0, true},
		{"HMAC only", "test-secret", "", "", 0, false},
		{"static RSA only", "", publicKey, "", 0, false},
		{"JWKS only", "", "", "/keys", 1, false},
		{"unavailable JWKS only", "", "", "/unavailable", 1, true},
		{"HMAC defers JWKS", "test-secret", "", "/unavailable", 0, false},
		{"static RSA defers JWKS", "", publicKey, "/unavailable", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			var url string
			if tc.endpoint != "" {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					if r.URL.Path != "/keys" {
						w.WriteHeader(http.StatusServiceUnavailable)
						return
					}
					doc := jwksDocument{Keys: []jsonWebKey{{
						Kty: "RSA", Kid: "test-key", E: "AQAB",
						N: base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
					}}}
					if err := json.NewEncoder(w).Encode(doc); err != nil {
						t.Error(err)
					}
				}))
				defer server.Close()
				url = server.URL + tc.endpoint
			}

			v, err := NewJWTVerifierWithOIDC(tc.secret, tc.pem, "", "", url, "sub")
			if got := requests.Load(); got != tc.wantRequests {
				t.Fatalf("got %d startup requests, want %d", got, tc.wantRequests)
			}
			if tc.wantErr {
				if err == nil || v != nil {
					t.Fatal("expected startup failure without a usable verification source")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if url == "" {
				if v.jwks != nil {
					t.Fatal("unexpected JWKS resolver")
				}
				return
			}
			if v.jwks == nil || v.jwks.url != url {
				t.Fatal("configured JWKS resolver missing or misdirected")
			}
			if got := v.jwks.client.Timeout; got != 2*time.Second {
				t.Errorf("JWKS timeout = %v, want 2s", got)
			}
			if tc.wantRequests == 1 {
				cached := v.jwks.keys["test-key"]
				if cached == nil || !key.PublicKey.Equal(cached) {
					t.Fatal("startup did not cache the expected RSA public key")
				}
			}
		})
	}
}

func TestJWTFallsBackWhenSubIsMissing(t *testing.T) {
	secret := "test-secret"
	token := jwtgo.NewWithClaims(jwtgo.SigningMethodHS256, jwtgo.MapClaims{
		"preferred_username": "dev-admin",
		"email":              "dev-admin@example.com",
		"roles":              []string{"admin"},
		"exp":                time.Now().Add(time.Hour).Unix(),
	})
	signed, err := token.SignedString([]byte(secret))
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	verifier, err := NewJWTVerifier(secret, "", "", "")
	if err != nil {
		t.Fatalf("new verifier: %v", err)
	}
	authCtx, err := verifier.ParseAuthContext("Bearer " + signed)
	if err != nil {
		t.Fatalf("parse auth context: %v", err)
	}
	if authCtx.UserID != "dev-admin" {
		t.Fatalf("expected fallback user id dev-admin, got %q", authCtx.UserID)
	}
	if authCtx.EffectiveActorID() != "dev-admin" {
		t.Fatalf("expected actor id fallback to user id, got %+v", authCtx)
	}
}
