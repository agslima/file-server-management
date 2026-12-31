package tasks

import (
	"context"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/adapters/queue/redisq"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

type workerTestQueue struct {
	task             *redisq.TaskPayload
	popErr           error
	popCalls         int
	nilFirstPop      bool
	cancelOnTerminal context.CancelFunc
	completeCalls    map[string]int
	failuresByStatus map[string]int
	statuses         []redisq.TaskStatus
	terminalStatusCh chan redisq.TaskStatus
	mu               sync.Mutex
}

func newWorkerTestQueue(task *redisq.TaskPayload) *workerTestQueue {
	return &workerTestQueue{
		task:             task,
		completeCalls:    map[string]int{},
		failuresByStatus: map[string]int{},
		terminalStatusCh: make(chan redisq.TaskStatus, 1),
	}
}

func (q *workerTestQueue) Pop(ctx context.Context) (*redisq.TaskPayload, error) {
	q.popCalls++
	if q.popCalls == 1 && q.nilFirstPop {
		return nil, nil
	}
	if q.popCalls == 1 && q.popErr != nil {
		return nil, q.popErr
	}
	if q.task != nil {
		t := q.task
		q.task = nil
		return t, nil
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func (q *workerTestQueue) Complete(_ context.Context, id, status, correlationID, message string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.completeCalls[status]++
	if pending := q.failuresByStatus[status]; pending > 0 {
		q.failuresByStatus[status] = pending - 1
		return errors.New("transient queue write error")
	}
	current := redisq.TaskStatus{TaskID: id, Status: status, CorrelationID: correlationID, Message: message}
	q.statuses = append(q.statuses, current)
	if status == "success" || status == "failed" {
		if q.cancelOnTerminal != nil {
			q.cancelOnTerminal()
		}
		select {
		case q.terminalStatusCh <- current:
		default:
		}
	}
	return nil
}

func (q *workerTestQueue) setStatusFailures(status string, failures int) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.failuresByStatus[status] = failures
}

func (q *workerTestQueue) completeCallsFor(status string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.completeCalls[status]
}

type workerTestStorage struct {
	processDelay   time.Duration
	createAttempts []string
	createErr      error
}

func (s *workerTestStorage) CreateFolder(ctx context.Context, path string) error {
	s.createAttempts = append(s.createAttempts, path)
	if s.processDelay <= 0 {
		return s.createErr
	}
	timer := time.NewTimer(s.processDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (s *workerTestStorage) AtomicWrite(context.Context, string, io.Reader) error { return nil }
func (s *workerTestStorage) Move(context.Context, string, string) error           { return nil }
func (s *workerTestStorage) Delete(context.Context, string) error                 { return nil }
func (s *workerTestStorage) Exists(context.Context, string) (bool, error)         { return false, nil }

func (s *workerTestStorage) List(context.Context, string) ([]storage.ObjectInfo, error) {
	return nil, nil
}
func (s *workerTestStorage) Open(context.Context, string) (io.ReadCloser, error) { return nil, nil }

func TestWorkerRetriesStatusPersistence(t *testing.T) {
	t.Setenv("WORKER_STATUS_RETRY_ATTEMPTS", "3")
	t.Setenv("WORKER_STATUS_RETRY_DELAY_MS", "1")
	t.Setenv("WORKER_TASK_PROCESS_TIMEOUT_MS", "1000")

	q := newWorkerTestQueue(&redisq.TaskPayload{
		ID:   "task-retry",
		Type: "create_folder",
		Params: map[string]string{
			"parent":         "tenants/acme/projects",
			"name":           "guardrail",
			"correlation_id": "req-retry-1",
		},
	})
	q.setStatusFailures("running", 2)

	worker := NewWorkerWithAudit(q, NewProcessorWithStorage(&workerTestStorage{}), logger.New("debug"), nil)
	ctx := t.Context()
	go worker.Start(ctx)

	select {
	case terminal := <-q.terminalStatusCh:
		if terminal.Status != "success" {
			t.Fatalf("expected success terminal status, got %+v", terminal)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for worker terminal status")
	}

	if attempts := q.completeCallsFor("running"); attempts != 3 {
		t.Fatalf("expected 3 attempts for running status persistence, got %d", attempts)
	}
}

func TestWorkerMarksTaskFailedOnProcessingTimeout(t *testing.T) {
	t.Setenv("WORKER_TASK_PROCESS_TIMEOUT_MS", "20")
	t.Setenv("WORKER_STATUS_RETRY_ATTEMPTS", "1")
	t.Setenv("WORKER_STATUS_RETRY_DELAY_MS", "0")

	q := newWorkerTestQueue(&redisq.TaskPayload{
		ID:   "task-timeout",
		Type: "create_folder",
		Params: map[string]string{
			"parent":         "tenants/acme/projects",
			"name":           "slow-folder",
			"correlation_id": "req-timeout-1",
		},
	})

	worker := NewWorkerWithAudit(q, NewProcessorWithStorage(&workerTestStorage{processDelay: 250 * time.Millisecond}), logger.New("debug"), nil)
	ctx := t.Context()
	go worker.Start(ctx)

	select {
	case terminal := <-q.terminalStatusCh:
		if terminal.Status != "failed" {
			t.Fatalf("expected failed terminal status due to timeout, got %+v", terminal)
		}
		if !strings.Contains(terminal.Message, "timed out") {
			t.Fatalf("expected timeout message, got %q", terminal.Message)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for worker terminal status")
	}
}

func TestWorkerStartStopsOnContextCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		q := newWorkerTestQueue(nil)
		q.popErr = errors.New("temporary pop error")
		w := NewWorker(q, NewProcessorWithStorage(&workerTestStorage{}), logger.New("debug"))
		done := make(chan struct{})
		go func() {
			defer close(done)
			w.Start(ctx)
		}()

		// Pause during the retry delay without advancing the virtual clock.
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("worker exited on a transient queue error before cancellation")
		default:
		}
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("cancellation did not interrupt the retry delay")
		}
		if q.popCalls != 1 || len(q.statuses) != 0 {
			t.Fatalf("expected one failed pop and no status writes, got %d pops and %+v", q.popCalls, q.statuses)
		}
	})
}

func TestWorkerProcessTaskIgnoresNilPayload(t *testing.T) {
	q := newWorkerTestQueue(nil)
	st := &workerTestStorage{}
	audit := &identityAudit{t: t}
	w := NewWorkerWithAudit(q, NewProcessorWithStorage(st), logger.New("debug"), audit)

	w.processTask(t.Context(), nil)

	if len(q.statuses) != 0 || len(st.createAttempts) != 0 || len(audit.events) != 0 {
		t.Fatalf("nil task caused side effects: statuses=%v paths=%v events=%v", q.statuses, st.createAttempts, audit.events)
	}
}

func TestWorkerStartContinuesAfterNilPayload(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	task := &redisq.TaskPayload{
		ID:     "task-after-nil",
		Type:   "create_folder",
		Params: map[string]string{"parent": "tenants/acme/projects", "name": "reports"},
	}
	q := newWorkerTestQueue(task)
	q.nilFirstPop = true
	q.cancelOnTerminal = cancel
	st := &workerTestStorage{}
	w := NewWorker(q, NewProcessorWithStorage(st), logger.New("debug"))

	w.Start(ctx)

	if q.popCalls != 2 || len(st.createAttempts) != 1 || st.createAttempts[0] != "tenants/acme/projects/reports" {
		t.Fatalf("worker did not process the task after a nil payload: pops=%d paths=%v", q.popCalls, st.createAttempts)
	}
	if len(q.statuses) != 2 || q.statuses[0].Status != "running" || q.statuses[1].Status != "success" {
		t.Fatalf("unexpected transitions after a nil payload: %+v", q.statuses)
	}
	for _, status := range q.statuses {
		if status.TaskID != task.ID {
			t.Errorf("status written for an unexpected task: %+v", status)
		}
	}
}

func TestWorkerStartProcessesTaskAndStops(t *testing.T) {
	for _, tc := range []struct {
		status string
		err    error
	}{
		{"success", nil},
		{"failed", errors.New("storage unavailable")},
	} {
		t.Run(tc.status, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			task := &redisq.TaskPayload{
				ID:     "task-stop",
				Type:   "create_folder",
				Params: map[string]string{"parent": "tenants/acme/projects", "name": "reports", "correlation_id": "req-stop"},
			}
			q := newWorkerTestQueue(task)
			q.cancelOnTerminal = cancel
			st := &workerTestStorage{createErr: tc.err}
			w := NewWorker(q, NewProcessorWithStorage(st), logger.New("debug"))
			done := make(chan struct{})
			go func() {
				defer close(done)
				w.Start(ctx)
			}()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("worker did not complete the task and stop")
			}
			if q.popCalls != 1 || len(st.createAttempts) != 1 || st.createAttempts[0] != "tenants/acme/projects/reports" {
				t.Fatalf("expected one pop and one folder creation attempt, got %d pops and paths %v", q.popCalls, st.createAttempts)
			}
			if len(q.statuses) != 2 {
				t.Fatalf("expected running and %s, got %+v", tc.status, q.statuses)
			}
			for i, want := range []string{"running", tc.status} {
				got := q.statuses[i]
				if got.Status != want || got.TaskID != task.ID || got.CorrelationID != "req-stop" {
					t.Fatalf("status %d: expected %s for task-stop with req-stop, got %+v", i, want, got)
				}
			}
		})
	}
}

type identityAudit struct {
	t      *testing.T
	events []string
}

func (a *identityAudit) EmitTaskEvent(_ context.Context, event, _, _, _ string, extra ...map[string]string) {
	a.events = append(a.events, event)
	if len(extra) != 1 || extra[0]["actor_id"] != "alice" || extra[0]["tenant_id"] != "acme" {
		a.t.Errorf("%s lost caller identity: %v", event, extra)
	}
}

func TestWorkerPreservesCallerIdentity(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(strconv.FormatBool(fail), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			q := newWorkerTestQueue(&redisq.TaskPayload{ID: "identity", Type: "create_folder", Params: map[string]string{"parent": "/tenants", "name": "acme", "actor_id": "alice", "tenant_id": "acme"}})
			q.cancelOnTerminal = cancel
			st := &workerTestStorage{}
			if fail {
				st.createErr = errors.New("storage failed")
			}
			a := &identityAudit{t: t}
			NewWorkerWithAudit(q, NewProcessorWithStorage(st), logger.New("info"), a).Start(ctx)
			terminal := "task.succeeded"
			if fail {
				terminal = "task.failed"
			}
			if len(a.events) < 3 || a.events[0] != "task.dequeued" || a.events[1] != "task.processing" || a.events[2] != terminal {
				t.Fatalf("unexpected lifecycle events: %v", a.events)
			}
		})
	}
}
