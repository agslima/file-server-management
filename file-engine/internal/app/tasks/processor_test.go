package tasks

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/adapters/queue/redisq"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

type processorTestStorage struct {
	createErr error
	calls     int
}

func (s *processorTestStorage) CreateFolder(context.Context, string) error {
	s.calls++
	if s.createErr != nil {
		return s.createErr
	}
	return nil
}

func (s *processorTestStorage) AtomicWrite(context.Context, string, io.Reader) error { return nil }
func (s *processorTestStorage) Move(context.Context, string, string) error           { return nil }
func (s *processorTestStorage) Delete(context.Context, string) error                 { return nil }
func (s *processorTestStorage) Exists(context.Context, string) (bool, error)         { return false, nil }

func (s *processorTestStorage) List(context.Context, string) ([]storage.ObjectInfo, error) {
	return nil, nil
}

func (s *processorTestStorage) Open(context.Context, string) (io.ReadCloser, error) { return nil, nil }

type concurrentProcessorTestStorage struct {
	*processorTestStorage
	started chan struct{}
	release chan struct{}
	calls   atomic.Int32
}

func (s *concurrentProcessorTestStorage) CreateFolder(ctx context.Context, _ string) error {
	s.calls.Add(1)
	select {
	case s.started <- struct{}{}:
	default:
	}
	select {
	case <-s.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestProcessorConcurrentDuplicateIdempotencyKeyRunsOnce(t *testing.T) {
	st := &concurrentProcessorTestStorage{
		processorTestStorage: &processorTestStorage{},
		started:              make(chan struct{}, 1),
		release:              make(chan struct{}),
	}
	p := NewProcessorWithStorage(st)
	task := &redisq.TaskPayload{Type: "create_folder", Params: map[string]string{
		"parent":          "tenants/acme",
		"name":            "docs",
		"idempotency_key": "idem-concurrent",
	}}

	firstDone := make(chan error, 1)
	go func() {
		firstDone <- p.Process(t.Context(), task)
	}()

	select {
	case <-st.started:
	case <-time.After(time.Second):
		t.Fatal("first task did not enter storage operation")
	}

	secondDone := make(chan error, 1)
	go func() {
		secondDone <- p.Process(t.Context(), task)
	}()
	select {
	case err := <-secondDone:
		if err != nil {
			t.Fatalf("concurrent duplicate should be safely ignored, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("concurrent duplicate did not return while first execution was in flight")
	}

	close(st.release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first task execution failed: %v", err)
	}
	if got := st.calls.Load(); got != 1 {
		t.Fatalf("expected exactly one storage execution for concurrent duplicate delivery, got %d", got)
	}
}

func TestProcessorIdempotencyMarksSeenOnlyAfterSuccess(t *testing.T) {
	st := &processorTestStorage{createErr: errors.New("boom")}
	p := NewProcessorWithStorage(st)
	task := &redisq.TaskPayload{Type: "create_folder", Params: map[string]string{
		"parent":          "tenants/acme",
		"name":            "docs",
		"idempotency_key": "idem-1",
	}}

	if err := p.Process(t.Context(), task); err == nil {
		t.Fatal("expected first run to fail")
	}

	st.createErr = nil
	if err := p.Process(t.Context(), task); err != nil {
		t.Fatalf("expected retry to execute and succeed, got %v", err)
	}
	if st.calls != 2 {
		t.Fatalf("expected task execution twice (failure then retry), got %d", st.calls)
	}
}

func TestProcessorIdempotencyEntriesExpire(t *testing.T) {
	st := &processorTestStorage{}
	p := NewProcessorWithStorage(st)

	now := time.Unix(1_000, 0)
	p.now = func() time.Time { return now }
	p.seenKeyTTL = 5 * time.Second

	task := &redisq.TaskPayload{Type: "create_folder", Params: map[string]string{
		"parent":          "tenants/acme",
		"name":            "docs",
		"idempotency_key": "idem-ttl",
	}}

	if err := p.Process(t.Context(), task); err != nil {
		t.Fatalf("expected first execution to succeed, got %v", err)
	}
	if err := p.Process(t.Context(), task); err != nil {
		t.Fatalf("expected duplicate execution to be skipped, got %v", err)
	}

	now = now.Add(6 * time.Second)
	if err := p.Process(t.Context(), task); err != nil {
		t.Fatalf("expected execution after TTL expiry to succeed, got %v", err)
	}

	if st.calls != 2 {
		t.Fatalf("expected executions before and after TTL expiry only, got %d", st.calls)
	}
}

func TestProcessorMissingParamErrorsAreExplicit(t *testing.T) {
	st := &processorTestStorage{}
	p := NewProcessorWithStorage(st)

	tests := []struct {
		name     string
		task     *redisq.TaskPayload
		expected string
	}{
		{
			name:     "create folder missing both",
			task:     &redisq.TaskPayload{Type: "create_folder", Params: map[string]string{}},
			expected: "missing params: parent,name",
		},
		{
			name:     "move file missing dst",
			task:     &redisq.TaskPayload{Type: "move_file", Params: map[string]string{"src": "a"}},
			expected: "missing param: dst",
		},
		{
			name:     "governed delete missing path",
			task:     &redisq.TaskPayload{Type: "governed_delete", Params: map[string]string{}},
			expected: "missing param: path",
		},
		{
			name:     "quarantine restore missing path",
			task:     &redisq.TaskPayload{Type: "quarantine_restore", Params: map[string]string{}},
			expected: "missing param: path",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := p.Process(t.Context(), tt.task)
			if err == nil {
				t.Fatalf("expected error for %s", tt.name)
			}
			if got := err.Error(); !strings.Contains(got, tt.expected) {
				t.Fatalf("expected error containing %q, got %q", tt.expected, got)
			}
		})
	}
}

func TestProcessorSeenKeysEvictToMaxEntries(t *testing.T) {
	st := &processorTestStorage{}
	p := NewProcessorWithStorage(st)
	p.seenKeyMaxEntries = 2

	now := time.Unix(2_000, 0)
	p.now = func() time.Time { return now }

	makeTask := func(key string) *redisq.TaskPayload {
		return &redisq.TaskPayload{Type: "create_folder", Params: map[string]string{
			"parent":          "tenants/acme",
			"name":            "docs",
			"idempotency_key": key,
		}}
	}

	if err := p.Process(t.Context(), makeTask("k1")); err != nil {
		t.Fatalf("k1 process failed: %v", err)
	}
	now = now.Add(1 * time.Second)
	if err := p.Process(t.Context(), makeTask("k2")); err != nil {
		t.Fatalf("k2 process failed: %v", err)
	}
	now = now.Add(1 * time.Second)
	if err := p.Process(t.Context(), makeTask("k3")); err != nil {
		t.Fatalf("k3 process failed: %v", err)
	}

	if len(p.seenKeys) != 2 {
		t.Fatalf("expected seen keys to be capped at 2, got %d", len(p.seenKeys))
	}
	if _, ok := p.seenKeys["k1"]; ok {
		t.Fatal("expected oldest key k1 to be evicted")
	}

	now = now.Add(1 * time.Second)
	if err := p.Process(t.Context(), makeTask("k2")); err != nil {
		t.Fatalf("expected duplicate k2 to be skipped, got %v", err)
	}
	if st.calls != 3 {
		t.Fatalf("expected exactly 3 storage calls, got %d", st.calls)
	}
}

func TestProcessorReserveIdempotencyKeyInFlightAndDuplicate(t *testing.T) {
	p := NewProcessorWithStorage(&processorTestStorage{})
	task := &redisq.TaskPayload{Params: map[string]string{"idempotency_key": "idem-state"}}

	got, owner := p.reserveIdempotencyKey(task)
	if got != reservationReserved || owner == nil {
		t.Fatalf("expected first reservation to reserve key, got %v", got)
	}
	if got, _ := p.reserveIdempotencyKey(task); got != reservationInFlight {
		t.Fatalf("expected second reservation while in-flight to be in-flight, got %v", got)
	}
	p.markSeen(owner)
	if got, _ := p.reserveIdempotencyKey(task); got != reservationDuplicate {
		t.Fatalf("expected reservation after markSeen to be duplicate, got %v", got)
	}
}

func TestMissingParamsErrorFormatting(t *testing.T) {
	if got := missingParamsError("parent").Error(); got != "missing param: parent" {
		t.Fatalf("unexpected single param error: %q", got)
	}
	if got := missingParamsError("parent", "name").Error(); !strings.Contains(got, "parent,name") {
		t.Fatalf("unexpected multi param error: %q", got)
	}
}

func TestProcessorActiveReservationSurvivesEviction(t *testing.T) {
	for _, mode := range []string{"capacity", "expiry"} {
		t.Run(mode, func(t *testing.T) {
			st := &concurrentProcessorTestStorage{
				processorTestStorage: &processorTestStorage{},
				started:              make(chan struct{}, 1),
				release:              make(chan struct{}),
			}
			p := NewProcessorWithStorage(st)
			var clock atomic.Int64
			clock.Store(time.Unix(1000, 0).UnixNano())
			p.now = func() time.Time { return time.Unix(0, clock.Load()) }
			p.seenKeyTTL = time.Second
			p.seenKeyMaxEntries = 1
			makeTask := func(key string) *redisq.TaskPayload {
				return &redisq.TaskPayload{Type: "create_folder", Params: map[string]string{"parent": "a", "name": "b", "idempotency_key": key}}
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- p.Process(ctx, makeTask("first")) }()
			select {
			case <-st.started:
			case <-time.After(time.Second):
				t.Fatal("first execution did not enter storage")
			}
			p.mu.Lock()
			heapSize := len(p.seenKeyExpiries)
			p.mu.Unlock()
			if heapSize != 0 {
				t.Fatal("active reservation entered completion heap")
			}
			if mode == "expiry" {
				clock.Add(int64(2 * time.Second))
			}
			probeCtx, stop := context.WithTimeout(ctx, time.Second)
			defer stop()
			if err := p.Process(probeCtx, makeTask("other")); !errors.Is(err, errIdempotencyCapacity) {
				t.Fatalf("new key at active capacity was not rejected: %v", err)
			}
			if err := p.Process(probeCtx, makeTask("first")); err != nil {
				t.Fatalf("in-flight duplicate reached storage or failed: %v", err)
			}
			if got := st.calls.Load(); got != 1 {
				t.Fatalf("in-flight duplicate reached storage: %d", got)
			}
			close(st.release)
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("first execution failed: %v", err)
				}
			case <-time.After(time.Second):
				t.Fatal("first execution did not finish")
			}
			if err := p.Process(ctx, makeTask("first")); err != nil || st.calls.Load() != 1 {
				t.Fatalf("completed key replayed immediately: err=%v calls=%d", err, st.calls.Load())
			}
			if err := p.Process(ctx, makeTask("other")); err != nil || st.calls.Load() != 2 {
				t.Fatalf("completed key did not make room: err=%v calls=%d", err, st.calls.Load())
			}
		})
	}
}

func TestProcessorReservationOwnershipAndHeapBound(t *testing.T) {
	p := NewProcessorWithStorage(&processorTestStorage{})
	p.seenKeyMaxEntries = 1
	task := &redisq.TaskPayload{Params: map[string]string{"idempotency_key": "key"}}
	for range 100 {
		state, owner := p.reserveIdempotencyKey(task)
		if state != reservationReserved || owner == nil {
			t.Fatalf("reservation unavailable after failure: %v", state)
		}
		p.releaseReservation(owner)
		if len(p.seenKeys) != 0 || len(p.seenKeyExpiries) != 0 {
			t.Fatal("failed reservations accumulated")
		}
	}
	_, stale := p.reserveIdempotencyKey(task)
	p.releaseReservation(stale)
	_, live := p.reserveIdempotencyKey(task)
	if stale == nil || live == nil || stale == live {
		t.Fatal("expected distinct reservation owners")
	}
	p.releaseReservation(stale)
	if p.seenKeys["key"] != live {
		t.Fatal("stale owner released replacement")
	}
	p.markSeen(stale)
	if !live.inFlight || len(p.seenKeyExpiries) != 0 {
		t.Fatal("stale owner completed replacement")
	}
	p.markSeen(live)
	p.markSeen(live)
	p.releaseReservation(live)
	if p.seenKeys["key"] != live || live.inFlight || len(p.seenKeyExpiries) != 1 {
		t.Fatal("completed reservation was released or inserted twice")
	}
}

func TestProcessorCapacityKeepsActiveAndEvictsCompleted(t *testing.T) {
	p := NewProcessorWithStorage(&processorTestStorage{})
	p.seenKeyMaxEntries = 2
	task := func(key string) *redisq.TaskPayload {
		return &redisq.TaskPayload{Params: map[string]string{"idempotency_key": key}}
	}
	_, active := p.reserveIdempotencyKey(task("active"))
	_, completed := p.reserveIdempotencyKey(task("completed"))
	if active == nil || completed == nil {
		t.Fatal("initial reservation failed")
	}
	p.markSeen(completed)
	state, admitted := p.reserveIdempotencyKey(task("new"))
	if state != reservationReserved || admitted == nil {
		t.Fatalf("new key was not admitted by evicting completed key: %v", state)
	}
	if p.seenKeys["active"] != active || p.seenKeys["completed"] != nil || len(p.seenKeys) != 2 || len(p.seenKeyExpiries) != 0 {
		t.Fatal("capacity eviction did not preserve the active reservation")
	}
	p.releaseReservation(active)
	p.releaseReservation(admitted)
}

func TestProcessorCanceledReservationReleasesCapacity(t *testing.T) {
	st := &concurrentProcessorTestStorage{
		processorTestStorage: &processorTestStorage{},
		started:              make(chan struct{}, 1),
		release:              make(chan struct{}),
	}
	p := NewProcessorWithStorage(st)
	p.seenKeyMaxEntries = 1
	task := func(key string) *redisq.TaskPayload {
		return &redisq.TaskPayload{Type: "create_folder", Params: map[string]string{"parent": "a", "name": "b", "idempotency_key": key}}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- p.Process(ctx, task("first")) }()
	select {
	case <-st.started:
	case <-time.After(time.Second):
		t.Fatal("first execution did not enter storage")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation not propagated: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled operation did not return")
	}
	close(st.release)
	if err := p.Process(t.Context(), task("next")); err != nil || st.calls.Load() != 2 {
		t.Fatalf("cancellation did not release capacity: err=%v calls=%d", err, st.calls.Load())
	}
}
