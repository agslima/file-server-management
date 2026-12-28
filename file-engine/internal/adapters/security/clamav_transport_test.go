package security

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/testutil/clamav"
)

func scannerTestIdentity(t *testing.T, name string, usage x509.ExtKeyUsage) (tls.Certificate, []byte, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{usage},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw})
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return cert, certPEM, keyPEM
}

func configureScannerTLS(t *testing.T, addr string, ca, cert, key []byte) {
	t.Helper()
	t.Setenv(envScannerType, "clamav")
	t.Setenv(envScannerAddress, addr)
	t.Setenv(envScannerTimeoutMs, "3000")
	dir := t.TempDir()
	for setting, data := range map[string][]byte{envScannerCA: ca, envScannerCert: cert, envScannerKey: key} {
		path := filepath.Join(dir, setting)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(setting, path)
	}
}

func serveScannerTLS(t *testing.T, cfg *tls.Config) string {
	t.Helper()
	ln, err := tls.Listen("tcp", "127.0.0.1:0", cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		data, err := clamav.ReadScanStream(conn)
		if err == nil && string(data) == "private upload" {
			_, _ = conn.Write([]byte("stream: OK\x00"))
		}
	}()
	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	return net.JoinHostPort("localhost", port)
}

func TestClamAVScannerMTLS(t *testing.T) {
	server, ca, _ := scannerTestIdentity(t, "localhost", x509.ExtKeyUsageServerAuth)
	wrong, wrongCA, _ := scannerTestIdentity(t, "other.invalid", x509.ExtKeyUsageServerAuth)
	_, cert, key := scannerTestIdentity(t, "file-engine", x509.ExtKeyUsageClientAuth)
	clients := x509.NewCertPool()
	clients.AppendCertsFromPEM(cert)
	otherClients := x509.NewCertPool()
	otherClients.AppendCertsFromPEM(wrongCA)
	for _, tc := range []struct {
		name    string
		server  tls.Certificate
		root    []byte
		clients *x509.CertPool
		auth    tls.ClientAuthType
		success bool
	}{
		{"authenticated stream", server, ca, clients, tls.RequireAndVerifyClientCert, true},
		{"wrong server name", wrong, wrongCA, clients, tls.RequireAndVerifyClientCert, false},
		{"untrusted server", server, wrongCA, clients, tls.RequireAndVerifyClientCert, false},
		{"untrusted client", server, ca, otherClients, tls.RequireAndVerifyClientCert, false},
		{"no client authentication", server, ca, clients, tls.NoClientCert, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr := serveScannerTLS(t, &tls.Config{MinVersion: tls.VersionTLS13, Certificates: []tls.Certificate{tc.server}, ClientCAs: tc.clients, ClientAuth: tc.auth})
			configureScannerTLS(t, addr, tc.root, cert, key)
			scanner, err := BuildMalwareScannerFromEnv()
			if err != nil {
				t.Fatal(err)
			}
			content := strings.NewReader("private upload")
			got, err := scanner.Scan(t.Context(), "", content)
			if tc.success {
				if err != nil || got.Status != ports.MalwareStatusClean {
					t.Fatalf("authenticated scan: %+v, %v", got, err)
				}
			} else if err == nil || content.Len() != len("private upload") {
				t.Fatalf("expected rejection before reading content: %+v, %v", got, err)
			}
		})
	}
}

func TestClamAVCannotDowngrade(t *testing.T) {
	_, ca, _ := scannerTestIdentity(t, "localhost", x509.ExtKeyUsageServerAuth)
	_, cert, _ := scannerTestIdentity(t, "file-engine", x509.ExtKeyUsageClientAuth)
	configureScannerTLS(t, defaultClamAVAddress, ca, cert, []byte("invalid"))
	if _, err := BuildMalwareScannerFromEnv(); err == nil {
		t.Fatal("accepted invalid client key")
	}
	t.Setenv(envScannerKey, "")
	if _, err := BuildMalwareScannerFromEnv(); err == nil {
		t.Fatal("ignored incomplete TLS configuration")
	}
	s := NewClamAVScanner("localhost:3310", time.Second)
	if _, err := s.Scan(t.Context(), "", strings.NewReader("private")); err == nil || !strings.Contains(err.Error(), "requires mTLS") {
		t.Fatalf("direct constructor allowed plaintext DNS: %v", err)
	}
}
