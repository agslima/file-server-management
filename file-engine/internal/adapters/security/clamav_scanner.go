package security

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
)

const (
	defaultScannerType   = "clamav"
	defaultClamAVAddress = "127.0.0.1:3310"
	defaultClamAVTimeout = 3 * time.Second
	envScannerType       = "MALWARE_SCANNER_TYPE"
	envProfile           = "ENV_PROFILE"
	envScannerAddress    = "MALWARE_SCANNER_ADDR"
	envScannerTimeoutMs  = "MALWARE_SCANNER_TIMEOUT_MS"
)

type ClamAVScanner struct {
	address   string
	timeout   time.Duration
	transport *tls.Config
}

// NewClamAVScanner accepts plaintext only on literal loopback addresses.
// Use BuildMalwareScannerFromEnv for remote mTLS connections.
func NewClamAVScanner(address string, timeout time.Duration) *ClamAVScanner {
	addr := strings.TrimSpace(address)
	if addr == "" {
		addr = defaultClamAVAddress
	}
	if timeout <= 0 {
		timeout = defaultClamAVTimeout
	}
	return &ClamAVScanner{address: addr, timeout: timeout}
}

// BuildMalwareScannerFromEnv validates the deployment configuration. A missing
// scanner type selects ClamAV; no invalid setting can fall back to the stub.
func BuildMalwareScannerFromEnv() (ports.MalwareScanner, error) {
	scannerType := strings.ToLower(strings.TrimSpace(os.Getenv(envScannerType)))
	if scannerType == "" {
		scannerType = defaultScannerType
	}
	switch scannerType {
	case "stub":
		profile := strings.ToLower(strings.TrimSpace(os.Getenv(envProfile)))
		if profile != "dev" && profile != "test" {
			return nil, fmt.Errorf("%s=stub requires %s=dev or test", envScannerType, envProfile)
		}
		return NewMalwareScannerStub(), nil
	case "clamav":
		return buildClamAVFromEnv()
	default:
		return nil, fmt.Errorf("%s must be clamav or stub", envScannerType)
	}
}

func buildClamAVFromEnv() (ports.MalwareScanner, error) {
	addr := strings.TrimSpace(os.Getenv(envScannerAddress))
	if addr == "" {
		addr = defaultClamAVAddress
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("invalid %s address format: %w", envScannerAddress, err)
	}
	if host == "" || strings.ContainsAny(host, " \t\r\n/\\@?#") {
		return nil, fmt.Errorf("invalid %s host: %q", envScannerAddress, host)
	}
	portNumber, portErr := strconv.ParseUint(port, 10, 16)
	if portErr != nil {
		return nil, fmt.Errorf("invalid %s port: %w", envScannerAddress, portErr)
	}
	if portNumber == 0 {
		return nil, fmt.Errorf("%s port cannot be 0", envScannerAddress)
	}

	timeout := defaultClamAVTimeout
	if raw := strings.TrimSpace(os.Getenv(envScannerTimeoutMs)); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid %s: %w", envScannerTimeoutMs, err)
		}
		if parsed <= 0 || parsed > int64((1<<63-1)/time.Millisecond) {
			return nil, fmt.Errorf("%s must be a positive integer number of milliseconds within time.Duration range", envScannerTimeoutMs)
		}
		timeout = time.Duration(parsed) * time.Millisecond
	}
	scanner := NewClamAVScanner(addr, timeout)
	scanner.transport, err = scannerTLSConfig(host)
	if err != nil {
		return nil, err
	}
	return scanner, nil
}

func (s *ClamAVScanner) Scan(ctx context.Context, _ string, content io.Reader) (ports.MalwareScanResult, error) {
	conn, err := s.dial(ctx)
	if err != nil {
		return ports.MalwareScanResult{}, fmt.Errorf("clamav dial: %w", err)
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline := time.Now().Add(s.timeout)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return ports.MalwareScanResult{}, fmt.Errorf("clamav deadline: %w", err)
	}
	if err := writeScanStream(conn, content); err != nil {
		return ports.MalwareScanResult{}, fmt.Errorf("clamav stream: %w", err)
	}

	// ReadSlice bounds the response and requires a complete NUL-terminated record.
	line, err := bufio.NewReader(conn).ReadSlice(0)
	if err != nil {
		return ports.MalwareScanResult{}, fmt.Errorf("clamav read: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return ports.MalwareScanResult{}, err
	}
	response := string(line[:len(line)-1])
	if response == "stream: OK" {
		return ports.MalwareScanResult{Status: ports.MalwareStatusClean, Engine: "clamav", Detail: response}, nil
	}
	if signature, ok := strings.CutPrefix(response, "stream: "); ok && strings.HasSuffix(signature, " FOUND") && len(signature) > len(" FOUND") {
		return ports.MalwareScanResult{Status: ports.MalwareStatusInfected, Engine: "clamav", Detail: response}, nil
	}
	return ports.MalwareScanResult{}, errors.New("clamav returned an unexpected scan response")
}

func writeScanStream(w io.Writer, content io.Reader) error {
	if err := writeScanBytes(w, []byte("zINSTREAM\x00")); err != nil {
		return err
	}
	buf := make([]byte, 32*1024)
	for {
		n, err := io.ReadFull(content, buf)
		if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
			return err
		}
		if n > 0 {
			var length [4]byte
			binary.BigEndian.PutUint32(length[:], uint32(n)) // #nosec G115 -- n is bounded by buf length
			if err := writeScanBytes(w, length[:]); err != nil {
				return err
			}
			if err := writeScanBytes(w, buf[:n]); err != nil {
				return err
			}
		}
		if err != nil {
			return writeScanBytes(w, []byte{0, 0, 0, 0})
		}
	}
}

func writeScanBytes(w io.Writer, b []byte) error {
	n, err := w.Write(b)
	if err == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return err
}
