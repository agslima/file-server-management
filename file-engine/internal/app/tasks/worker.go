package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/adapters/queue/redisq"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
	"github.com/agslima/file-server-management/file-engine/internal/observability"
)

const (
	workerContextDoneMessage   = "worker context done"
	defaultStatusRetryAttempts = 3
	defaultStatusRetryDelay    = 25 * time.Millisecond
	defaultTaskProcessTimeout  = 30 * time.Second
)

type Queue interface {
	Pop(ctx context.Context) (*redisq.TaskPayload, error)
	Complete(ctx context.Context, id, status, correlationID, message string) error
}

type AuditEmitter interface {
	EmitTaskEvent(ctx context.Context, event, taskID, correlationID, message string, metadata ...map[string]string)
}

type logAuditEmitter struct {
	log *logger.Logger
}

func (l *logAuditEmitter) EmitTaskEvent(_ context.Context, event, taskID, correlationID, message string, extra ...map[string]string) {
	fields := map[string]any{
		"event":          event,
		"task_id":        taskID,
		"correlation_id": correlationID,
		"request_id":     correlationID,
		"audit_message":  message,
	}
	if len(extra) > 0 {
		// Shared emitters also receive raw paths and identity claims for restricted sinks.
		metadata := make(map[string]string)
		for _, key := range []string{"source", "transport", "action", "result", "outcome", "reason", "tenant_id", "actor_id", "operation_id", "resource_sha256"} {
			if value, ok := extra[0][key]; ok {
				metadata[key] = value
			}
		}
		fields["metadata"] = metadata
	}
	l.log.Event("info", "task audit event", fields)
}

type Worker struct {
	q                     Queue
	p                     *Processor
	log                   *logger.Logger
	auditor               AuditEmitter
	failureAlertThreshold int64
	statusRetryAttempts   int
	statusRetryDelay      time.Duration
	taskProcessTimeout    time.Duration
}

type TaskErrorEnvelope struct {
	Code          string `json:"code"`
	Reason        string `json:"reason"`
	TenantID      string `json:"tenant_id,omitempty"`
	ActorID       string `json:"actor_id,omitempty"`
	RequestID     string `json:"request_id"`
	CorrelationID string `json:"correlation_id"`
}

func NewWorker(q Queue, p *Processor, log *logger.Logger) *Worker {
	return &Worker{
		q:                     q,
		p:                     p,
		log:                   log,
		auditor:               &logAuditEmitter{log: log},
		failureAlertThreshold: failureThresholdFromEnv(),
		statusRetryAttempts:   statusRetryAttemptsFromEnv(),
		statusRetryDelay:      statusRetryDelayFromEnv(),
		taskProcessTimeout:    taskProcessTimeoutFromEnv(),
	}
}

func NewWorkerWithAudit(q Queue, p *Processor, log *logger.Logger, auditor AuditEmitter) *Worker {
	if auditor == nil {
		auditor = &logAuditEmitter{log: log}
	}
	return &Worker{
		q:                     q,
		p:                     p,
		log:                   log,
		auditor:               auditor,
		failureAlertThreshold: failureThresholdFromEnv(),
		statusRetryAttempts:   statusRetryAttemptsFromEnv(),
		statusRetryDelay:      statusRetryDelayFromEnv(),
		taskProcessTimeout:    taskProcessTimeoutFromEnv(),
	}
}

func (w *Worker) Start(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			w.log.Info(workerContextDoneMessage)
			return
		default:
		}
		task, err := w.q.Pop(ctx)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				w.log.Info(workerContextDoneMessage)
				return
			}
			if !w.sleepWithContext(ctx, 1*time.Second) {
				w.log.Info(workerContextDoneMessage)
				return
			}
			continue
		}
		w.processTask(ctx, task)
	}
}

func (w *Worker) processTask(ctx context.Context, task *redisq.TaskPayload) {
	if task == nil {
		w.log.Event("warn", "worker received nil task payload", map[string]any{"event": "task.invalid_payload"})
		return
	}
	correlationID := task.Params["correlation_id"]
	if correlationID == "" {
		correlationID = task.Params["request_id"]
	}
	identity := map[string]string{}
	if actor := task.Params["actor_id"]; actor != "" {
		identity["actor_id"] = actor
	}
	if tenant := task.Params["tenant_id"]; tenant != "" {
		identity["tenant_id"] = tenant
	}
	w.auditor.EmitTaskEvent(ctx, "task.dequeued", task.ID, correlationID, "task_type="+task.Type, identity)
	w.auditor.EmitTaskEvent(ctx, "task.processing", task.ID, correlationID, "task_type="+task.Type, identity)
	w.log.Event("info", "worker task processing", map[string]any{
		"event":          "task.processing",
		"task_id":        task.ID,
		"correlation_id": correlationID,
		"request_id":     correlationID,
		"task_type":      task.Type,
	})
	w.recordStatus(ctx, task.ID, "running", correlationID, "task is running")

	err := w.processWithTimeout(ctx, task)

	if err != nil {
		msg := err.Error()
		if errors.Is(err, context.DeadlineExceeded) {
			msg = fmt.Sprintf("task processing timed out after %s", w.taskProcessTimeout)
		}
		w.log.Event("warn", "worker task failed", map[string]any{"event": "task.failed", "task_id": task.ID, "correlation_id": correlationID, "request_id": correlationID, "error": msg})
		w.recordStatus(ctx, task.ID, "failed", correlationID, w.failureEnvelope(task, correlationID, msg))
		w.auditor.EmitTaskEvent(ctx, "task.failed", task.ID, correlationID, msg, identity)
		if ev := mutationAuditEvent(task.Type, "failed"); ev != "" {
			w.auditor.EmitTaskEvent(ctx, ev, task.ID, correlationID, msg, identity)
		}
		w.maybeAlertOnFailures(correlationID)
	} else {
		w.log.Event("info", "worker task succeeded", map[string]any{"event": "task.succeeded", "task_id": task.ID, "correlation_id": correlationID, "request_id": correlationID})
		w.recordStatus(ctx, task.ID, "success", correlationID, successMessage(task.Type))
		w.auditor.EmitTaskEvent(ctx, "task.succeeded", task.ID, correlationID, "task completed", identity)
		if ev := mutationAuditEvent(task.Type, "succeeded"); ev != "" {
			w.auditor.EmitTaskEvent(ctx, ev, task.ID, correlationID, successMessage(task.Type), identity)
		}
	}
}

func (w *Worker) processWithTimeout(ctx context.Context, task *redisq.TaskPayload) error {
	if w.taskProcessTimeout <= 0 {
		return w.p.Process(ctx, task)
	}
	processCtx, cancel := context.WithTimeout(ctx, w.taskProcessTimeout)
	defer cancel()
	return w.p.Process(processCtx, task)
}

func (w *Worker) recordStatus(ctx context.Context, id, status, correlationID, message string) {
	if err := w.persistStatus(ctx, id, status, correlationID, message); err != nil {
		w.log.Event("warn", "task status update failed", map[string]any{
			"event": "task.status_update_failed", "task_id": id,
			"correlation_id": correlationID, "request_id": correlationID, "error": err.Error(),
		})
	}
}

func (w *Worker) persistStatus(ctx context.Context, id, status, correlationID, message string) error {
	attempts := max(w.statusRetryAttempts, 1)
	var err error
	for attempt := 1; attempt <= attempts; attempt++ {
		err = w.q.Complete(ctx, id, status, correlationID, message)
		if err == nil {
			return nil
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		if attempt < attempts && !w.sleepWithContext(ctx, w.statusRetryDelay) {
			return context.Canceled
		}
	}
	return err
}

func (w *Worker) sleepWithContext(ctx context.Context, delay time.Duration) bool {
	if delay <= 0 {
		return true
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (w *Worker) maybeAlertOnFailures(correlationID string) {
	if w.failureAlertThreshold <= 0 {
		return
	}
	total := observability.DefaultMetrics.FailedTasksTotal()
	if total > 0 && total%w.failureAlertThreshold == 0 {
		w.log.Event("warn", "task failure alert threshold reached", map[string]any{
			"event":           "task.failure.alert",
			"correlation_id":  correlationID,
			"request_id":      correlationID,
			"failed_tasks":    total,
			"alert_threshold": w.failureAlertThreshold,
		})
	}
}

func failureThresholdFromEnv() int64 {
	threshold := int64(5)
	if raw := os.Getenv("ALERT_TASK_FAILURE_THRESHOLD"); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil {
			threshold = parsed
		}
	}
	return threshold
}

func statusRetryAttemptsFromEnv() int {
	attempts := defaultStatusRetryAttempts
	if raw := os.Getenv("WORKER_STATUS_RETRY_ATTEMPTS"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			attempts = parsed
		}
	}
	return attempts
}

func statusRetryDelayFromEnv() time.Duration {
	delay := defaultStatusRetryDelay
	if raw := os.Getenv("WORKER_STATUS_RETRY_DELAY_MS"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed >= 0 {
			delay = time.Duration(parsed) * time.Millisecond
		}
	}
	return delay
}

func taskProcessTimeoutFromEnv() time.Duration {
	timeout := defaultTaskProcessTimeout
	if raw := os.Getenv("WORKER_TASK_PROCESS_TIMEOUT_MS"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			if parsed <= 0 {
				return 0
			}
			timeout = time.Duration(parsed) * time.Millisecond
		}
	}
	return timeout
}

func successMessage(taskType string) string {
	switch taskType {
	case "move_file":
		return "object moved"
	case "governed_delete":
		return "object deleted"
	case "quarantine_restore":
		return "object restored"
	default:
		return "folder created"
	}
}

func (w *Worker) failureEnvelope(task *redisq.TaskPayload, correlationID, reason string) string {
	envelope := TaskErrorEnvelope{
		Code:          "TASK_EXECUTION_FAILED",
		Reason:        strings.TrimSpace(reason),
		TenantID:      strings.TrimSpace(task.Params["tenant_id"]),
		ActorID:       strings.TrimSpace(task.Params["actor_id"]),
		RequestID:     correlationID,
		CorrelationID: correlationID,
	}
	if envelope.Reason == "" {
		envelope.Reason = "task execution failed"
	}
	b, err := json.Marshal(envelope)
	if err != nil {
		return envelope.Reason
	}
	return string(b)
}

func mutationAuditEvent(taskType, status string) string {
	if strings.TrimSpace(status) == "" {
		return ""
	}
	switch taskType {
	case "create_folder":
		return "folder.mutation." + status
	case "move_file", "governed_delete", "quarantine_restore":
		return "object.mutation." + status
	default:
		return ""
	}
}
