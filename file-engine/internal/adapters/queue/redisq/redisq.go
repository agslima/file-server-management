package redisq

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/logger"
	"github.com/agslima/file-server-management/file-engine/internal/observability"
)

var (
	ErrTaskNotFound     = errors.New("task not found")
	ErrQueueUnavailable = errors.New("queue unavailable")
)

type TaskPayload struct {
	ID     string            `json:"id"`
	Type   string            `json:"type"`
	Params map[string]string `json:"params"`
}

type TaskStatus struct {
	TaskID         string `json:"task_id"`
	Status         string `json:"status"`
	Message        string `json:"message,omitempty"`
	CorrelationID  string `json:"correlation_id,omitempty"`
	LastTransition string `json:"last_transition"`
	OwnerUserID    string `json:"owner_user_id,omitempty"`
	OwnerActorID   string `json:"owner_actor_id,omitempty"`
	TenantID       string `json:"tenant_id,omitempty"`
}

type RedisQueue struct {
	client              *redis.Client
	log                 *logger.Logger
	queueAlertThreshold int64
}

func NewRedisQueue(client *redis.Client) *RedisQueue {
	threshold := int64(100)
	if raw := os.Getenv("ALERT_QUEUE_DEPTH_THRESHOLD"); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil {
			threshold = parsed
		}
	}
	return &RedisQueue{client: client, log: logger.New(os.Getenv("LOG_LEVEL")), queueAlertThreshold: threshold}
}

func (q *RedisQueue) Pop(ctx context.Context) (*TaskPayload, error) {
	res, err := q.client.BLPop(ctx, 0*time.Second, "tasks").Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, ErrTaskNotFound
		}
		return nil, err
	}
	var t TaskPayload
	if err := json.Unmarshal([]byte(res[1]), &t); err != nil {
		return nil, err
	}
	q.observeQueueDepth(ctx, t.ID, t.Params["correlation_id"])
	if enqRaw := t.Params["enqueued_at_unix_nano"]; enqRaw != "" {
		if enq, err := strconv.ParseInt(enqRaw, 10, 64); err == nil {
			observability.DefaultMetrics.ObserveQueueLagMs(time.Since(time.Unix(0, enq)).Milliseconds())
		}
	}
	return &t, nil
}

func (q *RedisQueue) Complete(ctx context.Context, id, status, correlationID, message string) error {
	return q.SetStatus(ctx, id, status, correlationID, message)
}

func newTaskStatus(id, status, correlationID, message string) TaskStatus {
	return TaskStatus{
		TaskID:         id,
		Status:         status,
		Message:        message,
		CorrelationID:  correlationID,
		LastTransition: time.Now().UTC().Format(time.RFC3339Nano),
	}
}

func (q *RedisQueue) SetStatus(ctx context.Context, id, status, correlationID, message string) error {
	b, err := json.Marshal(newTaskStatus(id, status, correlationID, message))
	if err != nil {
		return err
	}
	if err := updateTaskStatus.Run(ctx, q.client, []string{"task:" + id}, b).Err(); err != nil {
		return err
	}
	observability.DefaultMetrics.ObserveStatus(status)
	return nil
}

func (q *RedisQueue) GetStatus(ctx context.Context, id string) (*TaskStatus, error) {
	raw, err := q.client.Get(ctx, "task:"+id).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, ErrTaskNotFound
		}
		return nil, err
	}
	var payload TaskStatus
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return &TaskStatus{TaskID: id, Status: raw}, nil
	}
	if payload.TaskID != id {
		// A legacy or inconsistent record cannot establish ownership.
		payload.OwnerUserID, payload.OwnerActorID, payload.TenantID = "", "", ""
		if payload.TaskID == "" {
			payload.TaskID = id
		}
	}
	return &payload, nil
}

func (q *RedisQueue) Enqueue(ctx context.Context, payload *TaskPayload) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	err = q.client.RPush(ctx, "tasks", string(b)).Err()
	return q.observeEnqueue(ctx, payload, err)
}

func (q *RedisQueue) observeEnqueue(ctx context.Context, payload *TaskPayload, err error) error {
	if err != nil {
		observability.DefaultMetrics.IncQueueBackpressureReject()
		q.log.Event("error", "queue.enqueue.rejected", map[string]any{"event": "queue.backpressure.reject", "reason": err.Error(), "task_id": payload.ID, "correlation_id": payload.Params["correlation_id"]})
		return fmt.Errorf("%w: %w", ErrQueueUnavailable, err)
	}
	observability.DefaultMetrics.IncEnqueued()
	q.observeQueueDepth(ctx, payload.ID, payload.Params["correlation_id"])
	return nil
}

func (q *RedisQueue) observeQueueDepth(ctx context.Context, taskID, correlationID string) {
	depth, err := q.client.LLen(ctx, "tasks").Result()
	if err != nil {
		return
	}
	observability.DefaultMetrics.SetQueueDepth(depth)
	if depth >= q.queueAlertThreshold {
		q.log.Event("warn", "queue depth alert threshold exceeded", map[string]any{
			"event":          "queue.depth.alert",
			"task_id":        taskID,
			"correlation_id": correlationID,
			"request_id":     correlationID,
			"queue_depth":    depth,
			"threshold":      q.queueAlertThreshold,
		})
	}
}

func (q *RedisQueue) EnqueueCreateFolder(ctx context.Context, parentPath, folderName, requestedBy, correlationID string) (string, error) {
	params := map[string]string{
		"parent":   parentPath,
		"name":     folderName,
		"by":       requestedBy,
		"actor_id": requestedBy,
	}
	parts := strings.SplitN(strings.TrimPrefix(path.Join(parentPath, folderName), "/"), "/", 3)
	if len(parts) >= 2 && parts[0] == "tenants" {
		params["tenant_id"] = parts[1]
	}
	return q.enqueueMutation(ctx, "create_folder", params, correlationID, nil)
}

func (q *RedisQueue) EnqueueObjectMove(ctx context.Context, sourcePath, destinationPath, actorID, tenantID, correlationID, idempotencyKey string) (string, error) {
	return q.enqueueMutation(ctx, "move_file", map[string]string{
		"src": sourcePath,
		"dst": destinationPath,
	}, correlationID, withActorTenantKey(actorID, tenantID, idempotencyKey))
}

func (q *RedisQueue) EnqueueGovernedDelete(ctx context.Context, objectPath, actorID, tenantID, correlationID, idempotencyKey string) (string, error) {
	return q.enqueueMutation(ctx, "governed_delete", map[string]string{
		"path": objectPath,
	}, correlationID, withActorTenantKey(actorID, tenantID, idempotencyKey))
}

func (q *RedisQueue) EnqueueQuarantineRestore(ctx context.Context, objectPath string, forceReprocess bool, actorID, tenantID, correlationID, idempotencyKey string) (string, error) {
	return q.enqueueMutation(ctx, "quarantine_restore", map[string]string{
		"path":            objectPath,
		"force_reprocess": strconv.FormatBool(forceReprocess),
	}, correlationID, withActorTenantKey(actorID, tenantID, idempotencyKey))
}

func withActorTenantKey(actorID, tenantID, key string) map[string]string {
	return map[string]string{
		"actor_id":        strings.TrimSpace(actorID),
		"tenant_id":       strings.TrimSpace(tenantID),
		"idempotency_key": strings.TrimSpace(key),
	}
}

func (q *RedisQueue) enqueueMutation(ctx context.Context, taskType string, params map[string]string, correlationID string, idempotency map[string]string) (string, error) {
	id := "task-" + newID()
	for k, v := range idempotency {
		if strings.TrimSpace(v) != "" {
			params[k] = strings.TrimSpace(v)
		}
	}
	params["correlation_id"] = correlationID
	params["request_id"] = correlationID
	params["enqueued_at_unix_nano"] = strconv.FormatInt(time.Now().UTC().UnixNano(), 10)

	task := &TaskPayload{ID: id, Type: taskType, Params: params}
	payload, err := json.Marshal(task)
	if err != nil {
		return "", fmt.Errorf("marshal task: %w", err)
	}
	initialStatus := newTaskStatus(id, "queued", correlationID, "task accepted")
	// Only a verified server-side principal, matching the enqueue attribution,
	// can establish ownership. Internal/legacy callers remain unowned.
	if caller, ok := auth.FromContext(ctx); ok && caller.UserID != "" &&
		caller.EffectiveActorID() != "" && caller.EffectiveActorID() == params["actor_id"] &&
		params["tenant_id"] != "" {
		initialStatus.OwnerUserID = caller.UserID
		initialStatus.OwnerActorID = caller.EffectiveActorID()
		initialStatus.TenantID = params["tenant_id"]
	}
	initial, err := json.Marshal(initialStatus)
	if err != nil {
		return "", fmt.Errorf("marshal initial status: %w", err)
	}

	keys := []string{"tasks", "task:" + id}
	if key := params["idempotency_key"]; key != "" {
		keys = append(keys, "task:idempotency:"+key)
	}
	result, err := publishMutation.Run(ctx, q.client, keys, id, payload, initial).Text()
	if err == nil && result != id {
		return result, nil
	}
	if err := q.observeEnqueue(ctx, task, err); err != nil {
		return "", err
	}
	observability.DefaultMetrics.ObserveStatus("queued")
	return id, nil
}

// Preserve the immutable ownership established at publication. A worker cannot
// supply ownership or upgrade missing/legacy ownership. Redis executes this
// read/modify/write atomically, including competing worker transitions.
var updateTaskStatus = redis.NewScript(`
local next = cjson.decode(ARGV[1])
local raw = redis.call("GET", KEYS[1])
if raw then
    local ok, old = pcall(cjson.decode, raw)
    if ok and type(old) == "table" and old.task_id == next.task_id
        and type(old.status) == "string" and old.status ~= ""
        and type(old.owner_user_id) == "string" and old.owner_user_id ~= ""
        and type(old.owner_actor_id) == "string" and old.owner_actor_id ~= ""
        and type(old.tenant_id) == "string" and old.tenant_id ~= "" then
        next.owner_user_id = old.owner_user_id
        next.owner_actor_id = old.owner_actor_id
        next.tenant_id = old.tenant_id
    end
end
return redis.call("SET", KEYS[1], cjson.encode(next))
`)

// Redis executes the script without interleaving worker commands. A duplicate
// returns its original ID without changing status. Redis does not roll back
// script errors, so remove the initial status if the queue rejects the push.
var publishMutation = redis.NewScript(`
if KEYS[3] then
    local existing = redis.call("GET", KEYS[3])
    if existing then return existing end
end
if not redis.call("SET", KEYS[2], ARGV[3], "NX") then
    return redis.error_reply("task status already exists")
end
local pushed = redis.pcall("RPUSH", KEYS[1], ARGV[2])
if type(pushed) == "table" and pushed.err then
    redis.call("DEL", KEYS[2])
    return pushed
end
if KEYS[3] then
    redis.call("SET", KEYS[3], ARGV[1], "EX", 86400)
end
return ARGV[1]
`)

func newID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return time.Now().UTC().Format("20060102150405.000000000")
	}
	return hex.EncodeToString(buf)
}
