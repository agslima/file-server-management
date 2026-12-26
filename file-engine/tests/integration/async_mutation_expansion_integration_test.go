package integration

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/adapters/queue/redisq"
	securityadp "github.com/agslima/file-server-management/file-engine/internal/adapters/security"
	localstorage "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/app/ports"
	"github.com/agslima/file-server-management/file-engine/internal/app/tasks"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
	"github.com/agslima/file-server-management/file-engine/internal/services"
)

type uploadMutationExecutor struct{ svc *services.UploadService }

func (e *uploadMutationExecutor) MoveObject(ctx context.Context, actorID, sourcePath, destinationPath string) error {
	_, err := e.svc.MoveObject(ctx, actorID, sourcePath, destinationPath)
	return err
}

func (e *uploadMutationExecutor) DeleteObject(ctx context.Context, actorID, objectPath string) error {
	return e.svc.DeleteObject(ctx, actorID, objectPath)
}

func (e *uploadMutationExecutor) RestoreQuarantinedObject(ctx context.Context, actorID, objectPath string, forceReprocess bool) error {
	_, err := e.svc.RestoreQuarantinedObject(ctx, actorID, objectPath, forceReprocess)
	return err
}

func (q *inMemoryQueue) enqueueTask(taskType string, params map[string]string, correlationID string) string {
	id := fmt.Sprintf("task-%d", time.Now().UnixNano())
	q.mu.Lock()
	q.statuses[id] = redisq.TaskStatus{TaskID: id, Status: "queued", CorrelationID: correlationID, Message: "task accepted"}
	q.transitions[id] = append(q.transitions[id], "queued")
	q.mu.Unlock()
	params["correlation_id"] = correlationID
	params["request_id"] = correlationID
	q.ch <- &redisq.TaskPayload{ID: id, Type: taskType, Params: params}
	return id
}

func TestAsyncMutationMoveObjectFlow(t *testing.T) {
	t.Parallel()
	rootDir := t.TempDir()
	st := localstorage.New(rootDir)
	svc := services.NewUploadService(st, securityadp.NewMalwareScannerStub(), services.UploadPolicy{})
	q := newInMemoryQueue()
	auditor := &inMemoryAuditor{}
	processor := tasks.NewProcessorWithMutationExecutor(st, &uploadMutationExecutor{svc: svc})
	worker := tasks.NewWorkerWithAudit(q, processor, logger.New("debug"), auditor)
	go worker.Start(t.Context())

	src := "/tenants/acme/docs/source.txt"
	dst := "/tenants/acme/docs/dest.txt"
	if _, err := svc.UploadStream(context.Background(), src, bytes.NewReader([]byte("payload")), ""); err != nil {
		t.Fatalf("seed upload failed: %v", err)
	}
	taskID := q.enqueueTask("move_file", map[string]string{"src": src, "dst": dst, "tenant_id": "acme", "actor_id": "admin-user", "idempotency_key": "idem-move-1"}, "req-move-1")

	waitForTaskSuccess(t, q, taskID)
	if _, err := st.Open(context.Background(), dst); err != nil {
		t.Fatalf("expected destination object after move: %v", err)
	}
	if _, err := st.Open(context.Background(), src); err == nil {
		t.Fatalf("expected source object to be moved away")
	}
	assertAuditContains(t, auditor.Snapshot(), "object.mutation.succeeded", taskID, "req-move-1")
}

func TestAsyncMutationGovernedDeleteFinalGateDenies(t *testing.T) {
	t.Parallel()
	rootDir := t.TempDir()
	st := localstorage.New(rootDir)
	svc := services.NewUploadService(st, securityadp.NewMalwareScannerStub(), services.UploadPolicy{})
	if err := svc.SetGovernancePolicy(services.GovernancePolicy{Default: services.TenantGovernancePolicy{}, Tenants: map[string]services.TenantGovernancePolicy{"acme": {RetentionSeconds: 3600}}}); err != nil {
		t.Fatalf("set governance policy: %v", err)
	}
	q := newInMemoryQueue()
	auditor := &inMemoryAuditor{}
	processor := tasks.NewProcessorWithMutationExecutor(st, &uploadMutationExecutor{svc: svc})
	worker := tasks.NewWorkerWithAudit(q, processor, logger.New("debug"), auditor)
	go worker.Start(t.Context())

	path := "/tenants/acme/docs/protected.txt"
	if _, err := svc.UploadStream(context.Background(), path, bytes.NewReader([]byte("payload")), ""); err != nil {
		t.Fatalf("seed upload failed: %v", err)
	}
	taskID := q.enqueueTask("governed_delete", map[string]string{"path": path, "tenant_id": "acme", "actor_id": "admin-user", "idempotency_key": "idem-delete-1"}, "req-delete-1")

	status := waitForTaskTerminal(t, q, taskID)
	if status.Status != "failed" {
		t.Fatalf("expected failed status for retention-blocked delete, got %+v", status)
	}
	if !strings.Contains(status.Message, "TASK_EXECUTION_FAILED") {
		t.Fatalf("expected stable error envelope in status message, got %q", status.Message)
	}
	if _, err := st.Open(context.Background(), path); err != nil {
		t.Fatalf("expected object to remain after governance deny: %v", err)
	}
	assertAuditContains(t, auditor.Snapshot(), "object.mutation.failed", taskID, "req-delete-1")
}

type restoreIntegrationScanner struct {
	calls int
	clean bool
}

func (s *restoreIntegrationScanner) Scan(_ context.Context, _ string, content io.Reader) (ports.MalwareScanResult, error) {
	if _, err := io.Copy(io.Discard, content); err != nil {
		return ports.MalwareScanResult{}, err
	}
	s.calls++
	if s.calls > 1 && s.clean {
		return ports.MalwareScanResult{Status: ports.MalwareStatusClean, Engine: "rescan"}, nil
	}
	return ports.MalwareScanResult{Status: ports.MalwareStatusInfected, Engine: "initial"}, nil
}

func TestAsyncMutationQuarantineRestoreFlow(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		clean bool
	}{
		{name: "clean_after_rescan", clean: true},
		{name: "infected_denied"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runQuarantineRestoreFlow(t, tc.clean)
		})
	}
}

func runQuarantineRestoreFlow(t *testing.T, clean bool) {
	t.Helper()
	const correlationID = "req-restore-1"
	ctx := context.Background()
	st := localstorage.New(t.TempDir())
	svc := services.NewUploadService(st, &restoreIntegrationScanner{clean: clean}, services.UploadPolicy{RequireCleanScan: true})
	q := newInMemoryQueue()
	auditor := &inMemoryAuditor{}
	processor := tasks.NewProcessorWithMutationExecutor(st, &uploadMutationExecutor{svc: svc})
	worker := tasks.NewWorkerWithAudit(q, processor, logger.New("debug"), auditor)

	path := "/tenants/acme/docs/restore.txt"
	seed, err := svc.UploadStream(ctx, path, bytes.NewReader([]byte("payload")), "")
	if err == nil || seed.ScanStatus != ports.MalwareStatusQuarantined {
		t.Fatalf("expected quarantined seed, got %+v, err=%v", seed, err)
	}
	go worker.Start(t.Context())
	taskID := q.enqueueTask("quarantine_restore", map[string]string{"path": path, "force_reprocess": "false", "tenant_id": "acme", "actor_id": "admin-user", "idempotency_key": "idem-restore-1"}, correlationID)

	status := waitForTaskTerminal(t, q, taskID)
	wantStatus, wantEvent := "failed", "object.mutation.failed"
	if clean {
		wantStatus, wantEvent = "success", "object.mutation.succeeded"
	}
	if status.Status != wantStatus {
		t.Fatalf("expected %s status, got %+v", wantStatus, status)
	}
	if !clean && !strings.Contains(status.Message, "TASK_EXECUTION_FAILED") {
		t.Fatalf("expected stable error envelope, got %q", status.Message)
	}
	published, err := st.Exists(ctx, path)
	if err != nil || published != clean {
		t.Fatalf("published=%v, err=%v; want %v", published, err, clean)
	}
	staged, err := st.Exists(ctx, seed.StagePath)
	if err != nil || staged == clean {
		t.Fatalf("staged=%v, err=%v; want %v", staged, err, !clean)
	}
	waitForAuditEvent(t, auditor, wantEvent, taskID, correlationID)
}

// The worker persists terminal status before emitting its audit event.
func waitForAuditEvent(t *testing.T, auditor *inMemoryAuditor, wantEvent, taskID, correlationID string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		for _, ev := range auditor.Snapshot() {
			if ev.event == wantEvent && ev.taskID == taskID && ev.correlationID == correlationID {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s audit event for task=%s correlation=%s", wantEvent, taskID, correlationID)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func waitForTaskSuccess(t *testing.T, q *inMemoryQueue, taskID string) {
	t.Helper()
	status := waitForTaskTerminal(t, q, taskID)
	if status.Status != "success" {
		t.Fatalf("expected success status, got %+v", status)
	}
}

func waitForTaskTerminal(t *testing.T, q *inMemoryQueue, taskID string) redisq.TaskStatus {
	t.Helper()
	const timeout = 3 * time.Second
	const interval = 20 * time.Millisecond
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	timeoutTimer := time.NewTimer(timeout)
	defer timeoutTimer.Stop()
	last := "missing"
	for {
		if st, ok := q.Status(taskID); ok && (st.Status == "success" || st.Status == "failed") {
			return st
		} else if ok {
			last = st.Status
		}
		select {
		case <-ticker.C:
		case <-timeoutTimer.C:
			t.Fatalf("timed out waiting for task %s terminal status (timeout=%s interval=%s last_status=%s)", taskID, timeout, interval, last)
		}
	}
}

func assertAuditContains(t *testing.T, events []auditEvent, expectedEvent, taskID, correlationID string) {
	t.Helper()
	for _, ev := range events {
		if ev.event == expectedEvent && ev.taskID == taskID && ev.correlationID == correlationID {
			return
		}
	}
	t.Fatalf("expected audit event %q for task=%s correlation=%s; got %+v", expectedEvent, taskID, correlationID, events)
}
