package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/adapters/queue/redisq"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
)

type m8StorageSpy struct {
	processorTestStorage
	mutations []string
}

func (s *m8StorageSpy) CreateFolder(_ context.Context, path string) error {
	s.mutations = append(s.mutations, "create:"+path)
	return errors.New("unexpected raw storage mutation")
}

func (s *m8StorageSpy) Move(_ context.Context, src, dst string) error {
	s.mutations = append(s.mutations, "move:"+src+":"+dst)
	return errors.New("unexpected raw storage mutation")
}

func (s *m8StorageSpy) Delete(_ context.Context, path string) error {
	s.mutations = append(s.mutations, "delete:"+path)
	return errors.New("unexpected raw storage mutation")
}

func (s *m8StorageSpy) AtomicWrite(_ context.Context, path string, _ io.Reader) error {
	s.mutations = append(s.mutations, "write:"+path)
	return errors.New("unexpected raw storage mutation")
}

func (s *m8StorageSpy) assertUntouched(t *testing.T) {
	t.Helper()
	if len(s.mutations) != 0 {
		t.Fatalf("direct storage mutation attempted: %v", s.mutations)
	}
}

type m8Executor struct {
	calls []string
	err   error
}

func (e *m8Executor) MoveObject(_ context.Context, actor, src, dst string) error {
	e.calls = append(e.calls, "move:"+actor+":"+src+":"+dst)
	return e.err
}

func (e *m8Executor) DeleteObject(_ context.Context, actor, path string) error {
	e.calls = append(e.calls, "delete:"+actor+":"+path)
	return e.err
}

func (e *m8Executor) RestoreQuarantinedObject(_ context.Context, actor, path string, force bool) error {
	mode := "false"
	if force {
		mode = "true"
	}
	e.calls = append(e.calls, "restore:"+actor+":"+path+":"+mode)
	return e.err
}

func TestM8GovernedDispatch(t *testing.T) {
	for _, tc := range []struct {
		name string
		kind string
		args map[string]string
		want string
	}{
		{"move", "move_file", map[string]string{"src": "a", "dst": "b", "actor_id": " alice "}, "move:alice:a:b"},
		{"delete", "governed_delete", map[string]string{"path": "a", "by": " alice "}, "delete:alice:a"},
		{"restore-force", "quarantine_restore", map[string]string{"path": "a", "actor_id": "alice", "force_reprocess": "TRUE"}, "restore:alice:a:true"},
		{"restore-default", "quarantine_restore", map[string]string{"path": "a", "actor_id": "alice"}, "restore:alice:a:false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			denied := errors.New("governance denied")
			executor := &m8Executor{err: denied}
			st := &m8StorageSpy{}
			p := NewProcessorWithMutationExecutor(st, executor)
			task := &redisq.TaskPayload{ID: "task-1", Type: tc.kind, Params: tc.args}
			task.Params["idempotency_key"] = "key"
			if err := p.Process(t.Context(), task); !errors.Is(err, denied) {
				t.Fatalf("executor denial not preserved: %v", err)
			}
			st.assertUntouched(t)
			executor.err = nil
			if err := p.Process(t.Context(), task); err != nil {
				t.Fatal(err)
			}
			if err := p.Process(t.Context(), task); err != nil {
				t.Fatal(err)
			}
			st.assertUntouched(t)
			if !reflect.DeepEqual(executor.calls, []string{tc.want, tc.want}) {
				t.Fatalf("governed executor calls differ: %v", executor.calls)
			}
		})
	}
}

func TestM8RejectsMissingGovernanceInputs(t *testing.T) {
	for _, kind := range []string{"governed_delete", "quarantine_restore"} {
		t.Run(kind, func(t *testing.T) {
			for _, params := range []map[string]string{{"actor_id": "alice"}, {"path": "a"}} {
				e := &m8Executor{}
				st := &m8StorageSpy{}
				p := NewProcessorWithMutationExecutor(st, e)
				if err := p.Process(t.Context(), &redisq.TaskPayload{Type: kind, Params: params}); err == nil || len(e.calls) != 0 {
					t.Fatalf("missing governance input accepted: err=%v calls=%v", err, e.calls)
				}
				st.assertUntouched(t)
			}
			st := &m8StorageSpy{}
			p := NewProcessorWithStorage(st)
			if err := p.Process(t.Context(), &redisq.TaskPayload{Type: kind, Params: map[string]string{"path": "a", "actor_id": "alice"}}); err == nil || !strings.Contains(err.Error(), "requires mutation executor") {
				t.Fatalf("missing executor accepted: %v", err)
			}
			st.assertUntouched(t)
		})
	}
}

func TestM8ReplayAndExpiryBoundary(t *testing.T) {
	st := &processorTestStorage{}
	p := NewProcessorWithStorage(st)
	now := time.Unix(100, 0)
	p.now = func() time.Time { return now }
	p.seenKeyTTL = time.Second
	task := &redisq.TaskPayload{Type: "create_folder", Params: map[string]string{"parent": "a/", "name": "b", "idempotency_key": " key "}}
	if err := p.Process(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	task.Params["idempotency_key"] = "key"
	now = now.Add(time.Second)
	if err := p.Process(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	if st.calls != 1 {
		t.Fatalf("completion replay executed again: %d", st.calls)
	}
	now = now.Add(time.Nanosecond)
	if err := p.Process(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	if st.calls != 2 {
		t.Fatalf("expired completed key did not execute: %d", st.calls)
	}
	task.Params["idempotency_key"] = " "
	for range 2 {
		if err := p.Process(t.Context(), task); err != nil {
			t.Fatal(err)
		}
	}
	if st.calls != 4 {
		t.Fatalf("blank key was deduplicated: %d", st.calls)
	}
}

func TestM8WorkerFailureEnvelopeAndStatus(t *testing.T) {
	q := newWorkerTestQueue(nil)
	st := &workerTestStorage{createErr: errors.New("storage unavailable")}
	w := NewWorker(q, NewProcessorWithStorage(st), logger.New("info"))
	w.statusRetryAttempts = 3
	w.statusRetryDelay = 0
	q.setStatusFailures("failed", 2)
	task := &redisq.TaskPayload{ID: "task-1", Type: "create_folder", Params: map[string]string{"parent": "a/", "name": "b", "actor_id": "alice", "tenant_id": "acme", "request_id": "req-1"}}
	w.processTask(t.Context(), task)
	if len(st.createAttempts) != 1 || st.createAttempts[0] != "a/b" {
		t.Fatalf("unexpected worker execution: %v", st.createAttempts)
	}
	if len(q.statuses) != 2 || q.statuses[0].Status != "running" || q.statuses[1].Status != "failed" {
		t.Fatalf("failure status transitions differ: %+v", q.statuses)
	}
	if q.completeCallsFor("failed") != 3 {
		t.Fatalf("terminal retry count differs: %d", q.completeCallsFor("failed"))
	}
	var envelope TaskErrorEnvelope
	if err := json.Unmarshal([]byte(q.statuses[1].Message), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Code != "TASK_EXECUTION_FAILED" || envelope.TenantID != "acme" || envelope.ActorID != "alice" || envelope.RequestID != "req-1" || envelope.CorrelationID != "req-1" || !strings.Contains(envelope.Reason, "storage unavailable") {
		t.Fatalf("failure envelope differs: %+v", envelope)
	}
	for _, status := range q.statuses {
		if status.TaskID != "task-1" || status.CorrelationID != "req-1" {
			t.Fatalf("status identity differs: %+v", status)
		}
	}
}

type m8StatusQueue struct {
	*workerTestQueue
	err   error
	calls int
	t     *testing.T
	limit int
}

func (q *m8StatusQueue) Complete(context.Context, string, string, string, string) error {
	q.calls++
	if q.calls > q.limit {
		q.t.Fatalf("status persistence exceeded bounded call count: %d", q.calls)
	}
	return q.err
}

func TestM8StatusRetryExhaustionAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		err      error
		attempts int
		want     int
	}{
		{"exhausted", errors.New("unavailable"), 3, 3},
		{"minimum", errors.New("unavailable"), 0, 1},
		{"canceled", context.Canceled, 3, 1},
		{"deadline", context.DeadlineExceeded, 3, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := &m8StatusQueue{workerTestQueue: newWorkerTestQueue(nil), err: tc.err, t: t, limit: tc.want}
			w := NewWorker(q, NewProcessorWithStorage(&workerTestStorage{}), logger.New("info"))
			w.statusRetryAttempts = tc.attempts
			w.statusRetryDelay = 0
			if err := w.persistStatus(t.Context(), "id", "failed", "req", "message"); !errors.Is(err, tc.err) || q.calls != tc.want {
				t.Fatalf("status persistence outcome differs: err=%v calls=%d", err, q.calls)
			}
		})
	}
}

func TestM8StaleExpiryDoesNotDeleteReplacement(t *testing.T) {
	st := &processorTestStorage{createErr: errors.New("first execution failed")}
	p := NewProcessorWithStorage(st)
	now := time.Unix(100, 0)
	p.now = func() time.Time { return now }
	p.seenKeyTTL = 10 * time.Second
	task := &redisq.TaskPayload{Type: "create_folder", Params: map[string]string{"parent": "a", "name": "b", "idempotency_key": "key"}}
	if err := p.Process(t.Context(), task); err == nil {
		t.Fatal("expected failure")
	}
	now = now.Add(5 * time.Second)
	st.createErr = nil
	if err := p.Process(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	now = now.Add(6 * time.Second)
	if err := p.Process(t.Context(), task); err != nil {
		t.Fatal(err)
	}
	if st.calls != 2 {
		t.Fatalf("stale expiry removed the replacement reservation: %d", st.calls)
	}
}

func TestM8CompletedKeyCapacityBoundary(t *testing.T) {
	st := &processorTestStorage{}
	p := NewProcessorWithStorage(st)
	p.seenKeyMaxEntries = 2
	now := time.Unix(100, 0)
	p.now = func() time.Time { return now }
	makeTask := func(key string) *redisq.TaskPayload {
		return &redisq.TaskPayload{Type: "create_folder", Params: map[string]string{"parent": "a", "name": "b", "idempotency_key": key}}
	}
	for _, key := range []string{"first", "second", "first", "second"} {
		if err := p.Process(t.Context(), makeTask(key)); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
	}
	if st.calls != 2 {
		t.Fatalf("completed reservation discarded at capacity boundary: %d", st.calls)
	}
	for _, step := range []struct {
		key   string
		calls int
	}{
		{"third", 3},
		{"second", 3},
		{"first", 4},
	} {
		if err := p.Process(t.Context(), makeTask(step.key)); err != nil {
			t.Fatal(err)
		}
		if st.calls != step.calls {
			t.Fatalf("completed key eviction order differs for %s: got %d calls, want %d", step.key, st.calls, step.calls)
		}
		now = now.Add(time.Second)
	}
}

func TestM8WorkerEnvironmentDefaultsAndBoundaries(t *testing.T) {
	t.Setenv("WORKER_STATUS_RETRY_ATTEMPTS", "")
	t.Setenv("WORKER_STATUS_RETRY_DELAY_MS", "")
	t.Setenv("WORKER_TASK_PROCESS_TIMEOUT_MS", "")
	t.Setenv("ALERT_TASK_FAILURE_THRESHOLD", "")
	if statusRetryAttemptsFromEnv() != 3 || statusRetryDelayFromEnv() != 25*time.Millisecond || taskProcessTimeoutFromEnv() != 30*time.Second || failureThresholdFromEnv() != 5 {
		t.Fatal("worker environment defaults differ")
	}
	t.Setenv("WORKER_STATUS_RETRY_ATTEMPTS", "0")
	t.Setenv("WORKER_STATUS_RETRY_DELAY_MS", "-1")
	t.Setenv("WORKER_TASK_PROCESS_TIMEOUT_MS", "bad")
	t.Setenv("ALERT_TASK_FAILURE_THRESHOLD", "bad")
	if statusRetryAttemptsFromEnv() != 3 || statusRetryDelayFromEnv() != 25*time.Millisecond || taskProcessTimeoutFromEnv() != 30*time.Second || failureThresholdFromEnv() != 5 {
		t.Fatal("invalid worker environment defaults differ")
	}
	t.Setenv("WORKER_STATUS_RETRY_ATTEMPTS", "1")
	t.Setenv("WORKER_STATUS_RETRY_DELAY_MS", "0")
	t.Setenv("WORKER_TASK_PROCESS_TIMEOUT_MS", "0")
	t.Setenv("ALERT_TASK_FAILURE_THRESHOLD", "0")
	if statusRetryAttemptsFromEnv() != 1 || statusRetryDelayFromEnv() != 0 || taskProcessTimeoutFromEnv() != 0 || failureThresholdFromEnv() != 0 {
		t.Fatal("worker environment boundary values differ")
	}
	t.Setenv("WORKER_STATUS_RETRY_ATTEMPTS", "4")
	t.Setenv("WORKER_STATUS_RETRY_DELAY_MS", "7")
	t.Setenv("WORKER_TASK_PROCESS_TIMEOUT_MS", "13")
	t.Setenv("ALERT_TASK_FAILURE_THRESHOLD", "8")
	if statusRetryAttemptsFromEnv() != 4 || statusRetryDelayFromEnv() != 7*time.Millisecond || taskProcessTimeoutFromEnv() != 13*time.Millisecond || failureThresholdFromEnv() != 8 {
		t.Fatal("worker environment explicit values differ")
	}
}

type m8ObservedContext struct {
	context.Context
	doneCalls int
}

func (c *m8ObservedContext) Done() <-chan struct{} {
	c.doneCalls++
	return c.Context.Done()
}

func TestM8RetryDelayCancellation(t *testing.T) {
	q := &m8StatusQueue{workerTestQueue: newWorkerTestQueue(nil), err: errors.New("unavailable"), t: t, limit: 1}
	w := NewWorker(q, NewProcessorWithStorage(&workerTestStorage{}), logger.New("info"))
	w.statusRetryAttempts = 3
	w.statusRetryDelay = time.Hour
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := w.persistStatus(ctx, "id", "failed", "req", "message"); !errors.Is(err, context.Canceled) || q.calls != 1 {
		t.Fatalf("retry delay did not respect cancellation: err=%v calls=%d", err, q.calls)
	}
	// A zero-duration timer and a canceled context may both be ready.
	// Observe the short-circuit directly rather than depending on select order.
	observed := &m8ObservedContext{Context: context.Background()}
	if !w.sleepWithContext(observed, 0) || observed.doneCalls != 0 {
		t.Fatalf("zero delay consulted context: %d", observed.doneCalls)
	}
}

func TestWorkerReservationCapacityReportsFailure(t *testing.T) {
	st := &workerTestStorage{}
	p := NewProcessorWithStorage(st)
	p.seenKeyMaxEntries = 1
	state, owner := p.reserveIdempotencyKey(&redisq.TaskPayload{Params: map[string]string{"idempotency_key": "active"}})
	if state != reservationReserved || owner == nil {
		t.Fatal("initial reservation failed")
	}
	defer p.releaseReservation(owner)
	q := newWorkerTestQueue(nil)
	w := NewWorker(q, p, logger.New("info"))
	w.statusRetryAttempts = 1
	w.processTask(t.Context(), &redisq.TaskPayload{ID: "rejected", Type: "create_folder", Params: map[string]string{"parent": "a", "name": "b", "idempotency_key": "other", "correlation_id": "req"}})
	if len(st.createAttempts) != 0 || len(q.statuses) != 2 || q.statuses[0].Status != "running" || q.statuses[1].Status != "failed" {
		t.Fatalf("capacity rejection did not produce failure without mutation: paths=%v statuses=%+v", st.createAttempts, q.statuses)
	}
	var envelope TaskErrorEnvelope
	if err := json.Unmarshal([]byte(q.statuses[1].Message), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Code != "TASK_EXECUTION_FAILED" || !strings.Contains(envelope.Reason, errIdempotencyCapacity.Error()) || envelope.CorrelationID != "req" {
		t.Fatalf("capacity failure envelope differs: %+v", envelope)
	}
}
