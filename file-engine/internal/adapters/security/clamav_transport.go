package security

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
)

const (
	envScannerCA   = "MALWARE_SCANNER_TLS_CA_FILE"
	envScannerCert = "MALWARE_SCANNER_TLS_CERT_FILE"
	envScannerKey  = "MALWARE_SCANNER_TLS_KEY_FILE"
)

func scannerTLSConfig(host string) (*tls.Config, error) {
	ca := strings.TrimSpace(os.Getenv(envScannerCA))
	cert := strings.TrimSpace(os.Getenv(envScannerCert))
	key := strings.TrimSpace(os.Getenv(envScannerKey))
	if ca == "" && cert == "" && key == "" && net.ParseIP(host).IsLoopback() {
		return nil, nil
	}
	if ca == "" || cert == "" || key == "" {
		return nil, fmt.Errorf("scanner mTLS requires %s, %s and %s", envScannerCA, envScannerCert, envScannerKey)
	}
	pem, err := os.ReadFile(ca) // #nosec G304 G703 -- deployment CA file from MALWARE_SCANNER_TLS_CA_FILE, independent of upload data
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", envScannerCA, err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("no certificates in %s", envScannerCA)
	}
	client, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		return nil, fmt.Errorf("load scanner client identity: %w", err)
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS13, RootCAs: roots, ServerName: host,
		Certificates: []tls.Certificate{client},
	}, nil
}

func (s *ClamAVScanner) dial(ctx context.Context) (net.Conn, error) {
	d := &net.Dialer{Timeout: s.timeout}
	if s.transport == nil {
		// Direct constructors must also reject plaintext DNS and remote IPs.
		host, _, err := net.SplitHostPort(s.address)
		if err != nil || !net.ParseIP(host).IsLoopback() {
			return nil, errors.New("remote ClamAV requires mTLS")
		}
		return d.DialContext(ctx, "tcp", s.address)
	}

	// Never send INSTREAM data to a server that skipped client authentication.
	cfg := s.transport.Clone()
	requested := false
	cfg.GetClientCertificate = func(info *tls.CertificateRequestInfo) (*tls.Certificate, error) {
		cert := &cfg.Certificates[0]
		if err := info.SupportsCertificate(cert); err != nil {
			return nil, fmt.Errorf("scanner rejected client identity: %w", err)
		}
		requested = true
		return cert, nil
	}
	dialer := tls.Dialer{NetDialer: d, Config: cfg}
	conn, err := dialer.DialContext(ctx, "tcp", s.address)
	if err != nil {
		return nil, err
	}
	if !requested {
		_ = conn.Close()
		return nil, errors.New("scanner did not request a client certificate")
	}
	return conn, nil
}
