package services

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	local "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

const (
	crashRoot  = "FSM_TEST_PUBLICATION_ROOT"
	crashPoint = "FSM_TEST_PUBLICATION_STOP"
	crashExit  = 37
)

type interruptedStore struct {
	*local.LocalStorage
	stop string
}

func (s interruptedStore) interrupt(point string) {
	if s.stop == point {
		os.Exit(crashExit)
	}
}

func (s interruptedStore) WriteGeneration(ctx context.Context, name string, body io.Reader, tag string) error {
	if err := s.LocalStorage.WriteGeneration(ctx, name, body, tag); err != nil {
		return err
	}
	if name == receiptPath {
		s.interrupt("renamed")
	}
	return nil
}

func (s interruptedStore) RetireGeneration(ctx context.Context, id storage.PublicationIdentity) error {
	if err := s.LocalStorage.RetireGeneration(ctx, id); err != nil {
		return err
	}
	s.interrupt("unlinked")
	return nil
}

func (s interruptedStore) WithReceipts(ctx context.Context, fn func(storage.Receipts) error) error {
	return s.LocalStorage.WithReceipts(ctx, func(j storage.Receipts) error {
		return fn(interruptedJournal{j, s.interrupt})
	})
}

type interruptedJournal struct {
	storage.Receipts
	interrupt func(string)
}

func (j interruptedJournal) Replace(key string, data []byte) error {
	var r publicationReceipt
	if err := json.Unmarshal(data, &r); err != nil {
		return err
	}
	if err := j.Receipts.Replace(key, data); err != nil {
		return err
	}
	switch {
	case !r.RetiredAt.IsZero():
		j.interrupt("retired")
	case r.Attempts > 0:
		j.interrupt("attempt")
	case !r.PublishedAt.IsZero():
		j.interrupt("published")
	case r.AwaitingWrite:
		j.interrupt("intent")
	default:
		j.interrupt("claimed")
	}
	return nil
}

// Exit without running defers, including the journal owner's unlock.
func TestPublicationProcessRestart(t *testing.T) {
	if root := os.Getenv(crashRoot); root != "" {
		svc := recordingService(interruptedStore{local.New(root), os.Getenv(crashPoint)})
		_, err := svc.UploadStream(actorContext(t), receiptPath, strings.NewReader("payload"), replayKey)
		t.Fatalf("interruption not reached: %v", err)
	}
	for _, point := range []string{"intent", "claimed", "renamed", "published", "attempt", "unlinked", "retired"} {
		t.Run(point, func(t *testing.T) {
			root := t.TempDir()
			ctx, cancel := context.WithTimeout(actorContext(t), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestPublicationProcessRestart$")
			cmd.Env = append(os.Environ(), crashRoot+"="+root, crashPoint+"="+point)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != crashExit {
				t.Fatalf("child: %v %s", err, out)
			}
			verifyRestart(t, ctx, root, point)
		})
	}
}

func verifyRestart(t *testing.T, ctx context.Context, root, point string) {
	t.Helper()
	st := &retirementFault{LocalStorage: local.New(root)}
	svc := recordingService(st)
	svc.scanner = contentScanFunc(func(context.Context, string, io.Reader) (ports.MalwareScanResult, error) {
		t.Fatal("replay invoked scanner")
		return ports.MalwareScanResult{}, nil
	})
	var saved *publicationReceipt
	err := st.WithReceipts(ctx, func(j storage.Receipts) error {
		var readErr error
		saved, readErr = readReceipt(j, requestKeys(actorContext(t), receiptPath, replayKey).current)
		return readErr
	})
	if err != nil || saved == nil {
		t.Fatalf("missing receipt after exit: %v", err)
	}
	assertRestartCopy(t, st, receiptPath, point != "intent" && point != "claimed")
	assertRestartCopy(t, st, saved.Meta.StagePath, point != "unlinked" && point != "retired")
	if point == "attempt" || point == "unlinked" {
		allowRetry(t, st)
	}
	ambiguous := point == "intent" || point == "claimed" || point == "renamed"
	for range 2 {
		assertRestartReplay(t, ctx, svc, saved.Meta.OperationID, ambiguous)
	}
	wantRemovals := int32(1)
	if ambiguous || point == "retired" {
		wantRemovals = 0
	}
	if st.writes.Load() != 0 || st.removals.Load() != wantRemovals {
		t.Fatalf("replay writes=%d removals=%d", st.writes.Load(), st.removals.Load())
	}
	assertRestartCopy(t, st, receiptPath, point != "intent" && point != "claimed")
	assertRestartCopy(t, st, saved.Meta.StagePath, ambiguous)
	if ambiguous {
		verifyReconciliationAfterExit(t, svc, st, saved.Meta, point)
	}
}

func assertRestartReplay(t *testing.T, ctx context.Context, svc *UploadService, operationID string, ambiguous bool) {
	t.Helper()
	m, err := svc.UploadStream(ctx, receiptPath, strings.NewReader("replacement"), replayKey)
	if ambiguous {
		if !errors.Is(err, ErrPublicationUncertain) {
			t.Fatalf("uncertain outcome returned %+v, %v", m, err)
		}
		return
	}
	if err != nil || !m.Replayed || m.CleanupPending || m.OperationID != operationID {
		t.Fatalf("replay: %+v, %v", m, err)
	}
}

func assertRestartCopy(t *testing.T, st storage.Storage, name string, want bool) {
	t.Helper()
	if ok, err := st.Exists(t.Context(), name); err != nil || ok != want {
		t.Fatalf("exists(%q) = %t, %v", name, ok, err)
	}
	if !want {
		return
	}
	f, err := st.Open(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(f)
	if err := errors.Join(err, f.Close()); err != nil || string(data) != "payload" {
		t.Fatalf("copy %s: %q, %v", name, data, err)
	}
}
