package security

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
)

func TestBuildMalwareScannerFromEnv(t *testing.T) {
	for _, tc := range []struct {
		name         string
		scannerType  string
		profile      string
		address      string
		timeout      string
		wantStub     bool
		wantAddress  string
		wantTimeout  time.Duration
		wantError    string
		wantAddrErr  bool
		wantParseErr error
	}{
		{name: "secure_default", wantAddress: defaultClamAVAddress, wantTimeout: defaultClamAVTimeout},
		{name: "dev_without_explicit_stub", profile: "dev", wantAddress: defaultClamAVAddress, wantTimeout: defaultClamAVTimeout},
		{name: "clamav_explicit", scannerType: "clamav", profile: "prod", address: "scanner:3310", timeout: "2500", wantAddress: "scanner:3310", wantTimeout: 2500 * time.Millisecond},
		{name: "clamav_ipv6", scannerType: "clamav", address: "[::1]:3310", wantAddress: "[::1]:3310", wantTimeout: defaultClamAVTimeout},
		{name: "stub_dev", scannerType: "stub", profile: "dev", wantStub: true},
		{name: "stub_test", scannerType: "stub", profile: "test", wantStub: true},
		{name: "stub_unset_profile", scannerType: "stub", wantError: envProfile},
		{name: "stub_stage", scannerType: "stub", profile: "stage", wantError: envProfile},
		{name: "stub_prod", scannerType: "stub", profile: "prod", wantError: envProfile},
		{name: "stub_unknown_profile", scannerType: "stub", profile: "typo", wantError: envProfile},
		{name: "unknown_scanner", scannerType: "clamv", profile: "dev", wantError: envScannerType},
		{name: "disabled_scanner", scannerType: "none", profile: "test", wantError: envScannerType},
		{name: "missing_port", address: "scanner", wantError: envScannerAddress, wantAddrErr: true},
		{name: "missing_host", address: ":3310", wantError: envScannerAddress},
		{name: "invalid_port", address: "scanner:abc", wantError: envScannerAddress, wantParseErr: strconv.ErrSyntax},
		{name: "port_zero", address: "scanner:0", wantError: envScannerAddress},
		{name: "port_overflow", address: "scanner:65536", wantError: envScannerAddress, wantParseErr: strconv.ErrRange},
		{name: "url_not_address", address: "http://scanner:3310", wantError: envScannerAddress},
		{name: "invalid_host", address: "bad host:3310", wantError: envScannerAddress},
		{name: "timeout_zero", timeout: "0", wantError: envScannerTimeoutMs},
		{name: "timeout_negative", timeout: "-1", wantError: envScannerTimeoutMs},
		{name: "timeout_malformed", timeout: "three", wantError: envScannerTimeoutMs, wantParseErr: strconv.ErrSyntax},
		{name: "timeout_duration_overflow", timeout: "9223372036855", wantError: envScannerTimeoutMs},
		{name: "timeout_integer_overflow", timeout: "999999999999999999999", wantError: envScannerTimeoutMs, wantParseErr: strconv.ErrRange},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(envScannerType, tc.scannerType)
			t.Setenv(envProfile, tc.profile)
			t.Setenv(envScannerAddress, tc.address)
			t.Setenv(envScannerTimeoutMs, tc.timeout)

			scanner, err := BuildMalwareScannerFromEnv()
			if tc.wantAddrErr {
				var addrErr *net.AddrError
				if !errors.As(err, &addrErr) || addrErr.Addr != tc.address {
					t.Fatalf("expected wrapped *net.AddrError for %q, got %v", tc.address, err)
				}
			}
			assertScannerParseError(t, err, tc.wantParseErr)
			if tc.wantError != "" {
				if err == nil || scanner != nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("expected %s configuration error and no scanner, got %T, %v", tc.wantError, scanner, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("build scanner: %v", err)
			}
			assertScannerConfig(t, scanner, tc.wantStub, tc.wantAddress, tc.wantTimeout)
		})
	}
}

func assertScannerParseError(t *testing.T, err, cause error) {
	t.Helper()
	if cause == nil {
		return
	}
	var numErr *strconv.NumError
	if !errors.As(err, &numErr) || !errors.Is(err, cause) {
		t.Fatalf("expected wrapped *strconv.NumError with cause %v, got %v", cause, err)
	}
}

func assertScannerConfig(t *testing.T, scanner ports.MalwareScanner, wantStub bool, wantAddress string, wantTimeout time.Duration) {
	t.Helper()
	if wantStub {
		if _, ok := scanner.(*MalwareScannerStub); !ok {
			t.Fatalf("expected explicit stub, got %T", scanner)
		}
		return
	}
	clamav, ok := scanner.(*ClamAVScanner)
	if !ok {
		t.Fatalf("expected ClamAV, got %T", scanner)
	}
	if clamav.address != wantAddress || clamav.timeout != wantTimeout {
		t.Fatalf("unexpected ClamAV configuration: address=%q timeout=%v", clamav.address, clamav.timeout)
	}
}

func TestClamAVScannerReturnsCleanAndInfected(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				content, err := readTestScanStream(c)
				if err != nil {
					return
				}
				if string(content) == "bad" {
					_, _ = c.Write([]byte("stream: Test-Signature FOUND\x00"))
					return
				}
				_, _ = c.Write([]byte("stream: OK\x00"))
			}(conn)
		}
	}()

	scanner := NewClamAVScanner(ln.Addr().String(), 500*time.Millisecond)
	clean, err := scanner.Scan(t.Context(), "/quarantine/acme/eicar.txt", strings.NewReader("ok"))
	if err != nil {
		t.Fatalf("clean scan error: %v", err)
	}
	if clean.Status != ports.MalwareStatusClean {
		t.Fatalf("expected clean status, got %+v", clean)
	}

	dirty, err := scanner.Scan(t.Context(), "/quarantine/acme/ordinary.txt", strings.NewReader("bad"))
	if err != nil {
		t.Fatalf("dirty scan error: %v", err)
	}
	if dirty.Status != ports.MalwareStatusInfected {
		t.Fatalf("expected infected status, got %+v", dirty)
	}
}

func readTestScanStream(r io.Reader) ([]byte, error) {
	command := make([]byte, len("zINSTREAM\x00"))
	if _, err := io.ReadFull(r, command); err != nil {
		return nil, err
	}
	if string(command) != "zINSTREAM\x00" {
		return nil, io.ErrUnexpectedEOF
	}
	var content []byte
	for {
		var header [4]byte
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return nil, err
		}
		n := binary.BigEndian.Uint32(header[:])
		if n == 0 {
			return content, nil
		}
		if n > 32*1024 {
			return nil, io.ErrUnexpectedEOF
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, err
		}
		content = append(content, buf...)
	}
}

func TestClamAVRejectsMalformedStreamVerdicts(t *testing.T) {
	for _, response := range []string{"stream: OK", "other: OK\x00", "stream: NOT OK\x00", "INSTREAM size limit exceeded. ERROR\x00"} {
		t.Run(response, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ln.Close() }()
			go func() {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				defer func() { _ = c.Close() }()
				if _, err := readTestScanStream(c); err == nil {
					_, _ = c.Write([]byte(response))
				}
			}()
			scanner := NewClamAVScanner(ln.Addr().String(), time.Second)
			result, err := scanner.Scan(t.Context(), "/ignored", strings.NewReader("payload"))
			if err == nil || result.Status == ports.MalwareStatusClean {
				t.Fatalf("unexpected clean verdict: %+v, %v", result, err)
			}
		})
	}
}
