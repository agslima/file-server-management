package integration

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	localstorage "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/services"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

type staticScanner struct {
	result ports.MalwareScanResult
}

func (s staticScanner) Scan(_ context.Context, _ string, content io.Reader) (ports.MalwareScanResult, error) {
	if _, err := io.Copy(io.Discard, content); err != nil {
		return ports.MalwareScanResult{}, err
	}
	return s.result, nil
}

func TestUploadScanGateDirtyPreventsPromotion(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st := localstorage.New(t.TempDir())
	svc := services.NewUploadService(st, staticScanner{result: ports.MalwareScanResult{Status: ports.MalwareStatusInfected, Engine: "stub-av", Detail: "signature matched"}}, services.UploadPolicy{
		MaxObjectSizeBytes: 1024,
		TenantQuotaBytes:   10 * 1024,
		RequestTimeout:     2 * time.Second,
		RequireCleanScan:   true,
	})

	limits := storage.DefaultStageLimits()
	limits.TenantCount = 1
	st.ConfigureStageLimits(limits)
	targetPath := "/tenants/acme/docs/eicar.txt"
	meta, err := svc.UploadStream(ctx, targetPath, bytes.NewReader([]byte("eicar-test-content")), "dirty-case")
	if err == nil {
		t.Fatal("expected dirty scanner result to block promotion")
	}
	if !strings.Contains(err.Error(), "malware scan gate blocked commit") {
		t.Fatalf("expected malware scan gate error, got %v", err)
	}

	if meta.StagePath == "" {
		t.Fatal("expected stage path to be captured")
	}

	finalExists, err := st.Exists(ctx, targetPath)
	if err != nil {
		t.Fatalf("check final exists: %v", err)
	}
	if finalExists {
		t.Fatalf("expected final path %q to not exist when scan is dirty", targetPath)
	}

	stageExists, err := st.Exists(ctx, meta.StagePath)
	if err != nil {
		t.Fatalf("check stage exists: %v", err)
	}
	if _, err := svc.Upload(ctx, targetPath, []byte("retry")); !errors.Is(err, storage.ErrStageCapacity) {
		t.Fatalf("retained stage must consume capacity: %v", err)
	}
	if !stageExists {
		t.Fatalf("expected quarantined stage path %q to remain for dirty scan", meta.StagePath)
	}
}

func TestUploadScanGateCleanPromotesObject(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	st := localstorage.New(t.TempDir())
	svc := services.NewUploadService(st, staticScanner{result: ports.MalwareScanResult{Status: ports.MalwareStatusClean, Engine: "stub-av", Detail: "clean"}}, services.UploadPolicy{
		MaxObjectSizeBytes: 1024,
		TenantQuotaBytes:   10 * 1024,
		RequestTimeout:     2 * time.Second,
		RequireCleanScan:   true,
	})

	targetPath := "/tenants/acme/docs/clean.txt"
	payload := []byte("clean-content")
	meta, err := svc.UploadStream(ctx, targetPath, bytes.NewReader(payload), "clean-case")
	if err != nil {
		t.Fatalf("expected clean scan to allow promotion, got %v", err)
	}

	finalExists, err := st.Exists(ctx, targetPath)
	if err != nil {
		t.Fatalf("check final exists: %v", err)
	}
	if !finalExists {
		t.Fatalf("expected final path %q to exist for clean scan", targetPath)
	}

	stageExists, err := st.Exists(ctx, meta.StagePath)
	if err != nil {
		t.Fatalf("check stage exists: %v", err)
	}
	if stageExists {
		t.Fatalf("expected stage path %q to be removed after clean promote", meta.StagePath)
	}

	r, err := st.Open(ctx, targetPath)
	if err != nil {
		t.Fatalf("open promoted file: %v", err)
	}
	defer func() { _ = r.Close() }()

	content := new(bytes.Buffer)
	if _, err := content.ReadFrom(r); err != nil {
		t.Fatalf("read promoted file: %v", err)
	}
	if !bytes.Equal(content.Bytes(), payload) {
		t.Fatalf("expected promoted payload %q, got %q", string(payload), content.String())
	}
}

func TestRecoveryDecisionReopen(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	open := func() *services.UploadService {
		svc := services.NewUploadService(localstorage.New(root), staticScanner{result: ports.MalwareScanResult{Status: ports.MalwareStatusUnknown}}, services.UploadPolicy{
			RequireCleanScan: true, ScanRetryAttempts: 1,
		})
		svc.ConfigurePublicationRecovery()
		return svc
	}
	const target = "/tenants/acme/docs/interrupted"
	m, err := open().Upload(ctx, target, []byte("pending"))
	if err == nil || m.StagePath == "" {
		t.Fatal("expected an unpublished stage")
	}
	req := services.ReconciliationRequest{Actor: "operator", Target: target, Operation: m.OperationID}
	for range 2 {
		if err := open().AbandonStage(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	if err := open().RebindStagePolicy(ctx, req); err != nil {
		t.Fatal(err)
	}
	stages, err := open().InspectStages(ctx, target)
	if err != nil || len(stages) != 1 || stages[0].Operation != req.Operation || stages[0].State != "abandoned" || stages[0].CleanupAttempts != 0 {
		t.Fatalf("unexpected stage after replay: %+v %v", stages, err)
	}
	if exists, err := localstorage.New(root).Exists(ctx, target); err != nil || exists {
		t.Fatalf("unexpected publication: %t %v", exists, err)
	}
}

type pausedSessionScan struct {
	entered chan struct{}
	resume  chan struct{}
}

func (p pausedSessionScan) Scan(ctx context.Context, _ string, content io.Reader) (ports.MalwareScanResult, error) {
	if _, err := io.Copy(io.Discard, content); err != nil {
		return ports.MalwareScanResult{}, err
	}
	close(p.entered)
	select {
	case <-ctx.Done():
		return ports.MalwareScanResult{}, ctx.Err()
	case <-p.resume:
		return ports.MalwareScanResult{Status: ports.MalwareStatusClean, Engine: "test"}, nil
	}
}

func TestSessionCapacityDuringScan(t *testing.T) {
	st := localstorage.New(t.TempDir())
	scan := pausedSessionScan{make(chan struct{}), make(chan struct{})}
	s := services.NewUploadService(st, scan, services.UploadPolicy{
		RequestTimeout: 5 * time.Second, RequireCleanScan: true, MaxObjectSizeBytes: 100, TenantQuotaBytes: 1000,
	})
	s.ConfigurePublicationRecovery()
	ctx := services.WithPublicationActor(t.Context(), "alice")
	const target = "/tenants/acme/docs/test.txt"
	id, err := s.StartResumableUploadForActor(target, "init", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UploadChunk(id, 0, []byte("data")); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s.FinalizeResumableUpload(ctx, id, "finish")
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("completion bypassed scanner: %v", err)
	case <-scan.entered:
	case <-time.After(6 * time.Second):
		t.Fatal("scanner timeout")
	}
	u, usageErr := s.StageCapacity(ctx, target)
	chunkErr := s.UploadChunk(id, 4, []byte("x"))
	_, duplicateErr := s.FinalizeResumableUpload(ctx, id, "finish")
	close(scan.resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if usageErr != nil || u.TenantBuffer.Bytes != 4 || u.ProcessBuffer.Sessions != 1 ||
		!errors.Is(chunkErr, services.ErrSessionSealed) || !errors.Is(duplicateErr, services.ErrSessionSealed) {
		t.Fatal(u, usageErr, chunkErr, duplicateErr)
	}
	u, err = s.StageCapacity(ctx, target)
	if err != nil || u.ProcessBuffer.Bytes != 0 || u.TenantBuffer.Sessions != 0 {
		t.Fatal(u, err)
	}
	r, err := st.Open(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if data, err := io.ReadAll(r); err != nil || string(data) != "data" {
		t.Fatal(string(data), err)
	}
}
