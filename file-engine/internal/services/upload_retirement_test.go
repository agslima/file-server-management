package services

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	localstorage "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/testutil/staging"
)

func TestStageDeleteFailureAfterPublication(t *testing.T) {
	for _, flow := range []string{"direct", "resumable", "retry", "restore"} {
		t.Run(flow, func(t *testing.T) {
			st := &staging.FailedDelete{Storage: localstorage.New(t.TempDir())}
			svc := NewUploadService(st, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}, UploadPolicy{RequireCleanScan: true, ScanRetryAttempts: 1})
			meta := publishWithFailedRetirement(t, svc, flow)
			if meta.ScanStatus != ports.MalwareStatusClean || !meta.CleanupPending || meta.OperationID == "" || svc.metadata[meta.Path] != meta {
				t.Fatalf("missing committed pending state: %+v", meta)
			}
			assertRetirementPayload(t, st, meta.Path)
			assertRetirementPayload(t, st, meta.StagePath)
			if st.Publications != 1 || st.Retirements != 1 {
				t.Fatalf("unexpected effects: %+v", st)
			}
			if flow == "retry" {
				assertRetryCleanupLink(t, svc, meta.OperationID)
			}
		})
	}
}

func assertRetirementPayload(t *testing.T, st *staging.FailedDelete, path string) {
	t.Helper()
	r, err := st.Open(t.Context(), path)
	if err != nil {
		t.Fatalf("open %q: %v", path, err)
	}
	b, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil || string(b) != "payload" {
		t.Fatalf("unexpected copy at %q: %q, %v", path, b, err)
	}
}

func assertRetryCleanupLink(t *testing.T, svc *UploadService, operationID string) {
	t.Helper()
	entries := svc.ListScanDLQ(true)
	if len(entries) == 0 {
		t.Fatal("missing scan DLQ entry after retry")
	}
	entry := entries[0]
	if !entry.Resolved || entry.PendingCleanupID != operationID {
		t.Fatalf("scan and cleanup conflated: %+v", entry)
	}
}

func publishWithFailedRetirement(t *testing.T, svc *UploadService, flow string) UploadMetadata {
	t.Helper()
	ctx := t.Context()
	const path = "/tenants/acme/docs/report.txt"
	var meta UploadMetadata
	var err error
	switch flow {
	case "resumable":
		id, startErr := svc.StartResumableUpload(path, "")
		if startErr != nil {
			t.Fatal(startErr)
		}
		if err := svc.UploadChunk(id, 0, []byte("payload")); err != nil {
			t.Fatal(err)
		}
		meta, err = svc.FinalizeResumableUpload(ctx, id, "complete")
	case "direct":
		meta, err = svc.UploadStream(ctx, path, strings.NewReader("payload"), "direct")
		replay, replayErr := svc.UploadStream(ctx, path, strings.NewReader("other"), "direct")
		if replayErr != nil || !replay.CleanupPending || replay.OperationID != meta.OperationID || !replay.Replayed {
			t.Fatalf("direct replay: %+v %v", replay, replayErr)
		}
	case "restore", "retry":
		clean := svc.scanner
		svc.scanner = alwaysFailScanner{}
		seed := quarantineForRestore(t, svc, "payload")
		svc.scanner = clean
		if flow == "retry" {
			meta, err = svc.RetryScanDLQ(ctx, svc.ListScanDLQ(false)[0].ID)
		} else {
			meta, err = svc.RestoreQuarantinedObject(ctx, "operator", seed.Path, false)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	return meta
}

type inconclusiveDelete struct {
	*localstorage.LocalStorage
	probeErr error
}

func (s inconclusiveDelete) Delete(context.Context, string) error { return nil }
func (s inconclusiveDelete) Exists(ctx context.Context, path string) (bool, error) {
	if s.probeErr != nil {
		return false, s.probeErr
	}
	return s.LocalStorage.Exists(ctx, path)
}

func TestStageRetirementRequiresConfirmedAbsence(t *testing.T) {
	for _, probeErr := range []error{nil, errors.New("probe failed")} {
		st := inconclusiveDelete{localstorage.New(t.TempDir()), probeErr}
		svc := NewUploadService(st, scannerStub{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean}}, UploadPolicy{RequireCleanScan: true})
		meta, err := svc.Upload(t.Context(), "/tenants/acme/docs/report.txt", []byte("payload"))
		if err != nil || !meta.CleanupPending {
			t.Fatalf("unverified retirement: %+v %v", meta, err)
		}
	}
}
