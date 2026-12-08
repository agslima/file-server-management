package worker

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

type stubQueue struct {
	mu        sync.Mutex
	tasks     []*Task
	popErr    error
	completed map[string]string
	onDone    func()
}

func (q *stubQueue) Pop(ctx context.Context) (*Task, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.tasks) > 0 {
		t := q.tasks[0]
		q.tasks = q.tasks[1:]
		return t, nil
	}
	if q.popErr != nil {
		return nil, q.popErr
	}
	return nil, nil
}

func (q *stubQueue) Complete(_ context.Context, id, status string) error {
	q.mu.Lock()
	if q.completed == nil {
		q.completed = make(map[string]string)
	}
	q.completed[id] = status
	onDone := q.onDone
	q.mu.Unlock()
	if onDone != nil {
		onDone()
	}
	return nil
}

type stubProcessor struct{}

func (p *stubProcessor) Process(_ context.Context, _ *Task) error {
	return nil
}

func TestWorkerStartStopsOnContextCancel(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	q := &stubQueue{popErr: errors.New("temporary pop error")}
	w := &Worker{Queue: q, Processor: &stubProcessor{}}

	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Start(ctx)
	}()

	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("worker did not stop promptly after context cancellation")
	}
}

func TestWorkerStartProcessesTaskAndStops(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	q := &stubQueue{
		tasks: []*Task{{ID: "task-1", Type: "create_folder"}},
		onDone: func() {
			cancel()
		},
	}
	w := &Worker{Queue: q, Processor: &stubProcessor{}}

	done := make(chan struct{})
	go func() {
		defer close(done)
		w.Start(ctx)
	}()

	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("worker did not complete task and stop")
	}

	q.mu.Lock()
	got := q.completed["task-1"]
	q.mu.Unlock()
	if got != "success" {
		t.Fatalf("expected task-1 status success, got %q", got)
	}
}
