package security

import (
	"bufio"
	"context"
	"fmt"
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
	address string
	timeout time.Duration
}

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
		return NewClamAVScanner(addr, timeout), nil
	default:
		return nil, fmt.Errorf("%s must be clamav or stub", envScannerType)
	}
}

func (s *ClamAVScanner) Scan(ctx context.Context, stagedPath string) (ports.MalwareScanResult, error) {
	d := net.Dialer{Timeout: s.timeout}
	conn, err := d.DialContext(ctx, "tcp", s.address)
	if err != nil {
		return ports.MalwareScanResult{}, fmt.Errorf("clamav dial: %w", err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(s.timeout))

	cmd := fmt.Sprintf("zSCAN %s\x00", stagedPath)
	if _, err := conn.Write([]byte(cmd)); err != nil {
		return ports.MalwareScanResult{}, fmt.Errorf("clamav write: %w", err)
	}

	reader := bufio.NewReader(conn)
	line, err := reader.ReadString('\x00')
	if err != nil && strings.TrimSpace(line) == "" {
		return ports.MalwareScanResult{}, fmt.Errorf("clamav read: %w", err)
	}
	response := strings.TrimSpace(strings.TrimSuffix(line, "\x00"))
	if strings.HasSuffix(response, "OK") {
		return ports.MalwareScanResult{Status: ports.MalwareStatusClean, Engine: "clamav", Detail: response}, nil
	}
	if strings.Contains(response, "FOUND") {
		return ports.MalwareScanResult{Status: ports.MalwareStatusInfected, Engine: "clamav", Detail: response}, nil
	}
	return ports.MalwareScanResult{Status: ports.MalwareStatusUnknown, Engine: "clamav", Detail: response}, nil
}
