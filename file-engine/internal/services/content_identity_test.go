package services

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	localstorage "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
)

// Only instrumented mutation runs stop at the first assertion failure.
// Normal service tests still run the entire suite.
func TestMain(m *testing.M) {
	flag.Parse()
	if os.Getenv("FSM_UPLOAD_MUTATION") == "1" {
		if err := flag.Set("test.failfast", "true"); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}

// A scanner that fails on every attempt must stop at its exact budget.
// The assertion inside the scanner also bounds an incorrect loop increment.
func TestContentIdentityBindingRetryBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const backoff = 2 * time.Second
		cause := errors.New("scanner unavailable")
		calls := 0
		start := time.Now()
		scanner := contentScanFunc(func(_ context.Context, _ string, _ io.Reader) (ports.MalwareScanResult, error) {
			calls++
			if calls > 2 {
				t.Fatalf("retry budget exceeded: %d calls", calls)
			}
			if elapsed := time.Since(start); elapsed != time.Duration(calls-1)*backoff {
				t.Fatalf("incorrect retry backoff: attempt=%d elapsed=%v", calls, elapsed)
			}
			return ports.MalwareScanResult{}, cause
		})
		svc := NewUploadService(nil, scanner, UploadPolicy{ScanRetryAttempts: 2, ScanRetryBackoff: backoff})
		_, attempts, err := svc.scanWithRetry(t.Context(), UploadMetadata{}, nil)
		if !errors.Is(err, cause) || attempts != 2 || calls != 2 {
			t.Fatalf("incorrect retry exhaustion: attempts=%d calls=%d err=%v", attempts, calls, err)
		}
		if elapsed := time.Since(start); elapsed != backoff {
			t.Fatalf("unexpected final-attempt backoff: %v", elapsed)
		}
	})
}

func TestContentIdentityBindingRetryCancellation(t *testing.T) {
	for _, preCancelled := range []bool{true, false} {
		name := "during_backoff"
		if preCancelled {
			name = "before_scan"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				calls := 0
				want := 1
				if preCancelled {
					want = 0
					cancel()
				}
				scanner := contentScanFunc(func(_ context.Context, _ string, _ io.Reader) (ports.MalwareScanResult, error) {
					calls++
					if calls > want {
						t.Fatalf("scanner called after cancellation: %d", calls)
					}
					cancel()
					return ports.MalwareScanResult{}, errors.New("scanner unavailable")
				})
				svc := NewUploadService(nil, scanner, UploadPolicy{ScanRetryAttempts: 2, ScanRetryBackoff: time.Hour})
				start := time.Now()
				_, attempts, err := svc.scanWithRetry(ctx, UploadMetadata{}, nil)
				if !errors.Is(err, context.Canceled) || attempts != want || calls != want || time.Since(start) != 0 {
					t.Fatalf("incorrect cancellation: attempts=%d calls=%d err=%v", attempts, calls, err)
				}
			})
		})
	}
}

type trailingReadError struct {
	cause error
}

func (r trailingReadError) Read(_ []byte) (int, error) { return 0, r.cause }

type stageErrorReadCloser struct {
	io.Reader
	io.Closer
}

type trailingStageErrorStorage struct {
	*localstorage.LocalStorage
	cause error
}

func (s trailingStageErrorStorage) Open(ctx context.Context, path string) (io.ReadCloser, error) {
	body, err := s.LocalStorage.Open(ctx, path)
	if err != nil || !strings.HasPrefix(path, "/quarantine/") {
		return body, err
	}
	return stageErrorReadCloser{Reader: io.MultiReader(body, trailingReadError{cause: s.cause}), Closer: body}, nil
}

func TestContentIdentityBindingTrailingReadError(t *testing.T) {
	const payload = "original"
	const stage = "/quarantine/acme/identity"
	cause := errors.New("trailing read failed")
	st := trailingStageErrorStorage{LocalStorage: localstorage.New(t.TempDir()), cause: cause}
	if err := st.AtomicWrite(t.Context(), stage, strings.NewReader(payload)); err != nil {
		t.Fatal(err)
	}
	scans := 0
	scanner := contentScanFunc(func(_ context.Context, _ string, content io.Reader) (ports.MalwareScanResult, error) {
		scans++
		_, err := io.Copy(io.Discard, content)
		return ports.MalwareScanResult{Status: ports.MalwareStatusClean}, err
	})
	svc := NewUploadService(st, scanner, UploadPolicy{RequireCleanScan: true, ScanRetryAttempts: 1})
	snapshot, err := svc.snapshotStagedContent(t.Context(), UploadMetadata{StagePath: stage, Size: int64(len(payload)), Checksum: contentIdentityDigest(payload)})
	if snapshot != nil {
		defer func() { _ = snapshot.Close() }()
	}
	if snapshot != nil || !errors.Is(err, cause) {
		t.Fatalf("trailing read error accepted: snapshot=%v err=%v", snapshot, err)
	}
	const target = "/tenants/acme/docs/identity.txt"
	meta, err := svc.Upload(t.Context(), target, []byte(payload))
	if err == nil || scans != 0 || meta.ScanStatus != ports.MalwareStatusQuarantined {
		t.Fatalf("trailing read error permitted scan or publication: scans=%d meta=%+v err=%v", scans, meta, err)
	}
	assertRestoreStorage(t, svc, target, meta.StagePath, false)
}

func TestContentIdentityBindingClosesSnapshot(t *testing.T) {
	for _, status := range []ports.MalwareScanStatus{ports.MalwareStatusClean, ports.MalwareStatusInfected} {
		t.Run(string(status), func(t *testing.T) {
			var snapshot *os.File
			scanner := contentScanFunc(func(_ context.Context, _ string, content io.Reader) (ports.MalwareScanResult, error) {
				t.Helper()
				counted, ok := content.(*countingReader)
				if !ok {
					t.Fatal("scanner did not receive counting reader")
				}
				section, ok := counted.r.(*io.SectionReader)
				if !ok {
					t.Fatal("scanner did not receive snapshot section")
				}
				reader, _, _ := section.Outer()
				snapshot, ok = reader.(*os.File)
				if !ok {
					t.Fatal("snapshot is not a file")
				}
				_, err := io.Copy(io.Discard, content)
				return ports.MalwareScanResult{Status: status}, err
			})
			svc := NewUploadService(localstorage.New(t.TempDir()), scanner, UploadPolicy{RequireCleanScan: true, ScanRetryAttempts: 1})
			_, err := svc.Upload(t.Context(), "/tenants/acme/docs/identity.txt", []byte("payload"))
			if (err == nil) != (status == ports.MalwareStatusClean) {
				t.Fatalf("unexpected upload verdict: %v", err)
			}
			if snapshot == nil {
				t.Fatal("no snapshot captured")
			}
			defer func() { _ = snapshot.Close() }()
			if _, err := snapshot.Stat(); !errors.Is(err, os.ErrClosed) {
				t.Fatalf("snapshot descriptor left open: %v", err)
			}
		})
	}
}

func TestContentIdentityBindingScanErrorLog(t *testing.T) {
	var output bytes.Buffer
	oldWriter, oldFlags := log.Writer(), log.Flags()
	log.SetOutput(&output)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(oldWriter)
		log.SetFlags(oldFlags)
	})
	for _, fail := range []bool{true, false} {
		output.Reset()
		cause := errors.New("synthetic scanner failure")
		scanner := contentScanFunc(func(_ context.Context, _ string, _ io.Reader) (ports.MalwareScanResult, error) {
			if fail {
				return ports.MalwareScanResult{}, cause
			}
			return ports.MalwareScanResult{Status: ports.MalwareStatusClean, Engine: "stub"}, nil
		})
		svc := NewUploadServiceWithLogger(nil, scanner, UploadPolicy{ScanRetryAttempts: 1}, logger.New("info"))
		meta := UploadMetadata{Path: "/tenants/acme/docs/identity.txt", StagePath: "/quarantine/acme/identity"}
		snapshot, err := os.CreateTemp(t.TempDir(), "snapshot-*")
		if err != nil {
			t.Fatal(err)
		}
		attempts, message := svc.scanStagedUpload(t.Context(), &meta, snapshot, nil)
		if err := snapshot.Close(); err != nil {
			t.Fatal(err)
		}
		if attempts != 1 || (message != "") != fail {
			t.Fatalf("unexpected scan outcome: attempts=%d message=%q", attempts, message)
		}
		var event struct {
			Message string `json:"message"`
			// RawMessage distinguishes an absent field from explicit JSON null.
			ScanError json.RawMessage `json:"scan_error"`
		}
		if err := json.Unmarshal(bytes.TrimSpace(output.Bytes()), &event); err != nil {
			t.Fatalf("decode scan event: %v", err)
		}
		present := len(event.ScanError) != 0
		if event.Message != "upload.scan.completed" || present != fail {
			t.Fatalf("incorrect scan_error field: %+v", event)
		}
		if fail {
			var scanError string
			if err := json.Unmarshal(event.ScanError, &scanError); err != nil {
				t.Fatalf("decode scan_error: %v", err)
			}
			if scanError != cause.Error() {
				t.Fatalf("scan_error=%q, want %q", scanError, cause.Error())
			}
		}
	}
}
