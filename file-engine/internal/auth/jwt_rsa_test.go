package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	jwtgo "github.com/golang-jwt/jwt/v5"
)

func newRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func rsaAuthorization(t *testing.T, key *rsa.PrivateKey, kid string) string {
	t.Helper()
	token := jwtgo.NewWithClaims(jwtgo.SigningMethodRS256, jwtgo.RegisteredClaims{Subject: "user-42"})
	token.Header["kid"] = kid
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return "Bearer " + signed
}

func checkRSAIdentity(t *testing.T, v *JWTVerifier, header string, accept bool) {
	t.Helper()
	ctx, err := v.ParseAuthContext(header)
	if accept {
		if err != nil || ctx.UserID != "user-42" {
			t.Errorf("expected authenticated subject, got user %q, err %v", ctx.UserID, err)
		}
	} else if err == nil || ctx.UserID != "" {
		t.Error("expected rejection without identity")
	}
}

func TestJWTStaticRSA(t *testing.T) {
	key := newRSAKey(t)
	valid := rsaAuthorization(t, key, "static")
	untrusted := rsaAuthorization(t, newRSAKey(t), "static")
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1)}
	cert, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	for _, block := range []pem.Block{
		{Type: "PUBLIC KEY", Bytes: der},
		{Type: "CERTIFICATE", Bytes: cert},
	} {
		t.Run(block.Type, func(t *testing.T) {
			v, err := NewJWTVerifier("", string(pem.EncodeToMemory(&block)), "", "")
			if err != nil {
				t.Fatal(err)
			}
			checkRSAIdentity(t, v, valid, true)
			checkRSAIdentity(t, v, untrusted, false)
		})
	}
	badCert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("invalid DER")})
	for _, invalid := range []string{"invalid PEM", string(badCert)} {
		if v, err := NewJWTVerifier("", invalid, "", ""); err == nil || v != nil {
			t.Error("invalid public key material must fail initialization")
		}
	}
}

func jwksResponse(t *testing.T, key *rsa.PrivateKey, kid string) string {
	t.Helper()
	doc, err := json.Marshal(jwksDocument{Keys: []jsonWebKey{{
		Kty: "RSA", Kid: kid, E: "AQAB", N: base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	return string(doc)
}

func TestJWTJWKSRotation(t *testing.T) {
	first, second := newRSAKey(t), newRSAKey(t)
	oldToken := rsaAuthorization(t, first, "first")
	newToken := rsaAuthorization(t, second, "second")
	var body atomic.Value
	body.Store(jwksResponse(t, first, "first"))
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(body.Load().(string)))
	}))
	defer server.Close()
	v, err := NewJWTVerifierWithOIDC("", "", "", "", server.URL, "")
	if err != nil {
		t.Fatal(err)
	}

	checkRSAIdentity(t, v, oldToken, true)
	if requests.Load() != 1 {
		t.Fatal("cached key should not trigger a refresh")
	}
	body.Store(jwksResponse(t, second, "second"))
	checkRSAIdentity(t, v, newToken, true)
	checkRSAIdentity(t, v, newToken, true)
	checkRSAIdentity(t, v, rsaAuthorization(t, first, "second"), false)
	if requests.Load() != 2 {
		t.Fatal("rotation should require exactly one refresh")
	}
	checkRSAIdentity(t, v, oldToken, false)
	checkRSAIdentity(t, v, rsaAuthorization(t, second, "unknown"), false)

	for _, invalid := range []string{
		"{",
		`{"keys":[]}`,
		`{"keys":[{"kty":"RSA","kid":"first","n":"!","e":"AQAB"}]}`,
		`{"keys":[{"kty":"RSA","kid":"first","n":"AQAB","e":"!"}]}`,
	} {
		body.Store(invalid)
		before := requests.Load()
		checkRSAIdentity(t, v, oldToken, false)
		checkRSAIdentity(t, v, newToken, true)
		if requests.Load() != before+1 {
			t.Fatal("failed refresh should preserve the last good key set")
		}
	}
	server.Close()
	checkRSAIdentity(t, v, oldToken, false)
	checkRSAIdentity(t, v, newToken, true)
}

func TestJWTConcurrentJWKSVerification(t *testing.T) {
	key := newRSAKey(t)
	header := rsaAuthorization(t, key, "current")
	doc := jwksResponse(t, key, "current")
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		_, _ = w.Write([]byte(doc))
	}))
	defer server.Close()
	// HMAC configuration defers the first JWKS fetch until an RSA token arrives.
	v, err := NewJWTVerifierWithOIDC("test-secret", "", "", "", server.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			<-start
			checkRSAIdentity(t, v, header, true)
		})
	}
	close(start)
	wg.Wait()
	if got := requests.Load(); got != 1 {
		t.Fatalf("concurrent JWKS requests = %d, want 1", got)
	}
}
