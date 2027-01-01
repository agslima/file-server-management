package security

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"
)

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
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestScannerStreamProgress$")
	cmd.Env = append(os.Environ(), "FSM_SCANNER_PROGRESS_CHILD=1")
	output, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("scan stream made no bounded progress: %v", ctx.Err())
	}
	if err != nil {
		t.Fatalf("wire framing child failed: %v\n%s", err, output)
	}
	// Exercise the same frames in the parent for ordinary coverage instrumentation.
	testScannerWireFrames(t)
}

func testScannerWireFrames(t *testing.T) {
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
