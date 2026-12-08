package worker

import (
	"context"
	"errors"
	"fmt"
	"time"
)

type Queue interface {
	Pop(ctx context.Context) (*Task, error)
	Complete(ctx context.Context, id, status string) error
}

type Processor interface {
	Process(ctx context.Context, task *Task) error
}

type Worker struct {
	Queue     Queue
	Processor Processor
}

func (w *Worker) Start(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		task, err := w.Queue.Pop(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return
			}
			timer := time.NewTimer(1 * time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		if task == nil {
			continue
		}
		err = w.Processor.Process(ctx, task)
		status := "success"
		if err != nil {
			status = "error: " + err.Error()
		}
		if err := w.Queue.Complete(ctx, task.ID, status); err != nil {
			fmt.Println("failed to complete task", task.ID, err)
		}
		fmt.Println("processed task", task.ID, status)
	}
}
