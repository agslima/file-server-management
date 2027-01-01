package security

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"flag"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/testutil/clamav"
)

// Mutation runs stop after the first detected mutant, so a later network test
// cannot hang on the same already-detected nonterminating stream fault.
func TestMain(m *testing.M) {
	flag.Parse()
	if os.Getenv("FSM_SCANNER_MUTATION") == "1" {
		if err := flag.Set("test.failfast", "true"); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}

func TestClamAVConstructorTimeout(t *testing.T) {
	for _, timeout := range []time.Duration{0, -time.Millisecond} {
		if got := NewClamAVScanner("", timeout).timeout; got != 3*time.Second {
			t.Fatalf("timeout %v: got %v, want 3s", timeout, got)
		}
	}
}

func TestScannerStreamProgress(t *testing.T) {
	// Isolate nonterminating framing regressions in a child test process.
	// The parent has a shorter deadline than the mutation runner.
	if os.Getenv("FSM_SCANNER_PROGRESS_CHILD") == "1" {
		testScannerWireFrames(t)
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatalf("locate test executable: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestScannerStreamProgress$")
	cmd.Env = append(os.Environ(), "FSM_SCANNER_PROGRESS_CHILD=1")
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("scan stream made no bounded progress: %v\n%s", ctx.Err(), output)
	}
	if err != nil {
		t.Fatalf("wire framing child failed: %v\n%s", err, output)
	}
	// Exercise the same frames in the parent for ordinary coverage instrumentation.
	testScannerWireFrames(t)
}

func testScannerWireFrames(t *testing.T) {
	t.Helper()
	const block = 32 * 1024
	for _, size := range []int{0, 1, block - 1, block, block + 1, 2 * block} {
		payload := make([]byte, size)
		for i := range payload {
			payload[i] = byte(i % 251)
		}
		var wire bytes.Buffer
		if err := writeScanStream(&wire, bytes.NewReader(payload)); err != nil {
			t.Fatalf("size %d: stream error: %v", size, err)
		}
		want := []byte("zINSTREAM\x00")
		for start := 0; start < size; start += block {
			end := min(start+block, size)
			var length [4]byte
			binary.BigEndian.PutUint32(length[:], uint32(end-start))
			want = append(want, length[:]...)
			want = append(want, payload[start:end]...)
		}
		want = append(want, 0, 0, 0, 0)
		if !bytes.Equal(wire.Bytes(), want) {
			t.Fatalf("size %d: wire framing mismatch: got %d bytes, want %d", size, wire.Len(), len(want))
		}
	}
}

type scannerErrorReader struct {
	partial []byte
	cause   error
}

func (r scannerErrorReader) Read(p []byte) (int, error) {
	return copy(p, r.partial), r.cause
}

func TestScannerStreamReadError(t *testing.T) {
	cause := errors.New("source read failed")
	for _, partial := range [][]byte{nil, []byte("partial")} {
		var wire bytes.Buffer
		err := writeScanStream(&wire, scannerErrorReader{partial: partial, cause: cause})
		if !errors.Is(err, cause) || wire.String() != "zINSTREAM\x00" {
			t.Fatalf("read error must abort stream before framing partial content: err=%v, wire=%x", err, wire.Bytes())
		}
	}
}

type scannerShortWriter struct {
	cause error
}

func (w scannerShortWriter) Write(p []byte) (int, error) {
	return len(p) - 1, w.cause
}

func TestScannerShortWrites(t *testing.T) {
	cause := errors.New("destination failed")
	for _, tc := range []struct {
		writeErr error
		want     error
	}{
		{want: io.ErrShortWrite},
		{writeErr: cause, want: cause},
	} {
		if err := writeScanBytes(scannerShortWriter{cause: tc.writeErr}, []byte("payload")); !errors.Is(err, tc.want) {
			t.Fatalf("short write: got %v, want %v", err, tc.want)
		}
	}
}

func TestBuildMalwareScannerFromEnv(t *testing.T) {
	t.Setenv(envScannerCA, "")
	t.Setenv(envScannerCert, "")
	t.Setenv(envScannerKey, "")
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
		{name: "secure_default", wantAddress: defaultClamAVAddress, wantTimeout: 3 * time.Second},
		{name: "dev_without_explicit_stub", profile: "dev", wantAddress: defaultClamAVAddress, wantTimeout: 3 * time.Second},
		{name: "clamav_explicit", scannerType: "clamav", profile: "prod", address: "127.0.0.1:3311", timeout: "2500", wantAddress: "127.0.0.1:3311", wantTimeout: 2500 * time.Millisecond},
		{name: "remote_dns", address: "scanner:3310", wantError: envScannerCA},
		{name: "remote_ip", address: "192.0.2.1:3310", wantError: envScannerCA},
		{name: "remote_ipv6", address: "[2001:db8::1]:3310", wantError: envScannerCA},
		{name: "localhost_requires_tls", address: "localhost:3310", wantError: envScannerCA},
		{name: "clamav_ipv6", scannerType: "clamav", address: "[::1]:3310", wantAddress: "[::1]:3310", wantTimeout: 3 * time.Second},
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
		{name: "timeout_maximum", wantAddress: "127.0.0.1:3310", timeout: "9223372036854", wantTimeout: 9223372036854 * time.Millisecond},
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
	addr := clamav.StartServer(t)
	scanner := NewClamAVScanner(addr, 500*time.Millisecond)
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

func TestClamAVRejectsMalformedStreamVerdicts(t *testing.T) {
	for _, response := range []string{"stream: OK", "other: OK\x00", "stream: NOT OK\x00", "stream:  FOUND\x00", "INSTREAM size limit exceeded. ERROR\x00"} {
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
				if _, err := clamav.ReadScanStream(c); err == nil {
					_, _ = c.Write([]byte(response))
				}
			}()
			scanner := NewClamAVScanner(ln.Addr().String(), time.Second)
			result, err := scanner.Scan(t.Context(), "/ignored", strings.NewReader("payload"))
			if err == nil || result.Status == ports.MalwareStatusClean || result.Status == ports.MalwareStatusInfected {
				t.Fatalf("unexpected accepted verdict: %+v, %v", result, err)
			}
		})
	}
}
