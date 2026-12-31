package redisq

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/agslima/file-server-management/file-engine/internal/observability"
)

// Intercept commands before any connection is opened. These tests exercise the
// adapter's Go behavior; the REDIS_TEST_ADDR tests exercise the actual Lua script.
type queueCommandHook struct{ process redis.ProcessHook }

func (h queueCommandHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h queueCommandHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func (h queueCommandHook) ProcessHook(redis.ProcessHook) redis.ProcessHook { return h.process }

func unitQueue(t *testing.T, process redis.ProcessHook) *RedisQueue {
	t.Helper()
	// Tests stay sequential because the production metrics singleton is shared.
	previous := observability.DefaultMetrics
	observability.DefaultMetrics = observability.NewMetrics()
	t.Cleanup(func() { observability.DefaultMetrics = previous })
	t.Setenv("ALERT_QUEUE_DEPTH_THRESHOLD", "100")
	client := redis.NewClient(&redis.Options{Addr: "unused", MaxRetries: -1})
	t.Cleanup(func() { _ = client.Close() })
	client.AddHook(queueCommandHook{process: process})
	return NewRedisQueue(client)
}

func requireQueueMetrics(t *testing.T, lines ...string) {
	t.Helper()
	snapshot := "\n" + observability.DefaultMetrics.SnapshotPrometheus()
	for _, line := range lines {
		if !strings.Contains(snapshot, "\n"+line+"\n") {
			t.Errorf("missing metric %q in:\n%s", line, snapshot)
		}
	}
}

func checkQueuedStatus(t *testing.T, raw []byte, id string) {
	t.Helper()
	var status TaskStatus
	if err := json.Unmarshal(raw, &status); err != nil {
		t.Fatal(err)
	}
	if status.TaskID != id || status.Status != "queued" || status.CorrelationID != "request" || status.Message != "task accepted" {
		t.Fatalf("incorrect initial status: %+v", status)
	}
	if _, err := time.Parse(time.RFC3339Nano, status.LastTransition); err != nil {
		t.Fatalf("invalid transition timestamp %q: %v", status.LastTransition, err)
	}
}

func TestRedisQueueAlertThreshold(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int64
	}{
		{"", 100}, {"37", 37}, {"0", 0}, {"invalid", 100}, {"9223372036854775808", 100},
	} {
		t.Run(tc.value, func(t *testing.T) {
			t.Setenv("ALERT_QUEUE_DEPTH_THRESHOLD", tc.value)
			if got := NewRedisQueue(nil).queueAlertThreshold; got != tc.want {
				t.Fatalf("threshold=%d want %d", got, tc.want)
			}
		})
	}
}

func TestRedisQueuePopPayloadAndLag(t *testing.T) {
	for _, tc := range []struct {
		name, enqueued string
		params         bool
		lagCount       string
	}{
		{"timestamp", strconv.FormatInt(time.Now().Add(-time.Second).UnixNano(), 10), true, "1"},
		{"invalid-timestamp", "invalid", true, "0"},
		{"missing-timestamp", "", true, "0"},
		{"nil-params", "", false, "0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := &TaskPayload{ID: "task-pop", Type: "create_folder"}
			if tc.params {
				want.Params = map[string]string{"correlation_id": "request", "enqueued_at_unix_nano": tc.enqueued}
			}
			raw, err := json.Marshal(want)
			if err != nil {
				t.Fatal(err)
			}
			q := unitQueue(t, func(ctx context.Context, cmd redis.Cmder) error {
				if ctx != t.Context() {
					t.Fatal("caller context was not forwarded")
				}
				switch cmd.Name() {
				case "blpop":
					if !reflect.DeepEqual(cmd.Args(), []any{"blpop", "tasks", int64(0)}) {
						t.Fatalf("unexpected blocking pop: %v", cmd.Args())
					}
					cmd.(*redis.StringSliceCmd).SetVal([]string{"tasks", string(raw)})
				case "llen":
					cmd.(*redis.IntCmd).SetVal(2)
				default:
					t.Fatalf("unexpected command: %v", cmd.Args())
				}
				return nil
			})
			got, err := q.Pop(t.Context())
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("Pop=%+v error=%v want %+v", got, err, want)
			}
			requireQueueMetrics(t, "fileengine_queue_depth 2", "fileengine_queue_lag_ms_count "+tc.lagCount)
		})
	}
}

func TestRedisQueuePopErrors(t *testing.T) {
	rejected := errors.New("Redis unavailable")
	for _, tc := range []struct {
		name string
		err  error
		want error
	}{
		{"empty", redis.Nil, ErrTaskNotFound},
		{"connection", rejected, rejected},
		{"canceled", context.Canceled, context.Canceled},
		{"malformed-json", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := unitQueue(t, func(_ context.Context, cmd redis.Cmder) error {
				if cmd.Name() != "blpop" {
					t.Fatalf("unexpected command after failed pop: %v", cmd.Args())
				}
				cmd.(*redis.StringSliceCmd).SetVal([]string{"tasks", "{"})
				return tc.err
			})
			got, err := q.Pop(t.Context())
			if got != nil || err == nil {
				t.Fatalf("failed pop returned task=%+v error=%v", got, err)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("error=%v want %v", err, tc.want)
			}
			if tc.want == nil {
				if _, ok := errors.AsType[*json.SyntaxError](err); !ok {
					t.Fatalf("JSON error lost: %v", err)
				}
			}
			requireQueueMetrics(t, "fileengine_queue_lag_ms_count 0")
		})
	}
}

func TestRedisQueueGetStatusCompatibility(t *testing.T) {
	rejected := errors.New("Redis unavailable")
	for _, tc := range []struct {
		name, raw string
		replyErr  error
		want      *TaskStatus
		wantErr   error
	}{
		{"missing", "", redis.Nil, nil, ErrTaskNotFound},
		{"connection", "", rejected, nil, rejected},
		{"legacy", "running", nil, &TaskStatus{TaskID: "task-status", Status: "running"}, nil},
		{
			"missing-id", `{"status":"queued","correlation_id":"request"}`, nil,
			&TaskStatus{TaskID: "task-status", Status: "queued", CorrelationID: "request"}, nil,
		},
		{
			"structured", `{"task_id":"stored-id","status":"failed","message":"denied","last_transition":"timestamp"}`, nil,
			&TaskStatus{TaskID: "stored-id", Status: "failed", Message: "denied", LastTransition: "timestamp"}, nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := unitQueue(t, func(_ context.Context, cmd redis.Cmder) error {
				if !reflect.DeepEqual(cmd.Args(), []any{"get", "task:task-status"}) {
					t.Fatalf("unexpected status lookup: %v", cmd.Args())
				}
				cmd.(*redis.StringCmd).SetVal(tc.raw)
				return tc.replyErr
			})
			got, err := q.GetStatus(t.Context(), "task-status")
			if !errors.Is(err, tc.wantErr) || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("GetStatus=%+v error=%v want %+v error=%v", got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestRedisQueueStatusPersistenceAndMetrics(t *testing.T) {
	rejected := errors.New("status write rejected")
	for _, tc := range []struct {
		name, status, metric string
		complete             bool
		err                  error
	}{
		{"running", "running", "fileengine_tasks_running_total 1", false, nil},
		{"complete", "success", "fileengine_tasks_succeeded_total 1", true, nil},
		{"rejected", "success", "fileengine_tasks_succeeded_total 0", true, rejected},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := unitQueue(t, func(_ context.Context, cmd redis.Cmder) error {
				args := cmd.Args()
				if cmd.Name() != "set" || len(args) != 3 || args[1] != "task:task-status" {
					t.Fatalf("unexpected persistent status write: %v", args)
				}
				var status TaskStatus
				if err := json.Unmarshal([]byte(args[2].(string)), &status); err != nil {
					t.Fatal(err)
				}
				if status.TaskID != "task-status" || status.Status != tc.status || status.CorrelationID != "request" || status.Message != "message" {
					t.Fatalf("incorrect status record: %+v", status)
				}
				if _, err := time.Parse(time.RFC3339Nano, status.LastTransition); err != nil {
					t.Fatal(err)
				}
				cmd.(*redis.StatusCmd).SetVal("OK")
				return tc.err
			})
			write := q.SetStatus
			if tc.complete {
				write = q.Complete
			}
			if err := write(t.Context(), "task-status", tc.status, "request", "message"); !errors.Is(err, tc.err) {
				t.Fatalf("status write error=%v want %v", err, tc.err)
			}
			requireQueueMetrics(t, tc.metric)
		})
	}
}

func TestRedisQueueMutationPayloads(t *testing.T) {
	for _, tc := range []struct {
		name, taskType string
		params         map[string]string
		enqueue        func(*RedisQueue) (string, error)
	}{
		{
			"move", "move_file",
			map[string]string{"src": "/source", "dst": "/destination", "actor_id": "actor", "tenant_id": "acme", "idempotency_key": "key"},
			func(q *RedisQueue) (string, error) {
				return q.EnqueueObjectMove(t.Context(), "/source", "/destination", " actor ", " acme ", "request", " key ")
			},
		},
		{
			"delete-without-key", "governed_delete",
			map[string]string{"path": "/object", "actor_id": "actor", "tenant_id": "acme"},
			func(q *RedisQueue) (string, error) {
				return q.EnqueueGovernedDelete(t.Context(), "/object", "actor", "acme", "request", " \t ")
			},
		},
		{
			"restore-force", "quarantine_restore",
			map[string]string{"path": "/quarantine/object", "force_reprocess": "true", "actor_id": "actor", "tenant_id": "acme", "idempotency_key": "key"},
			func(q *RedisQueue) (string, error) {
				return q.EnqueueQuarantineRestore(t.Context(), "/quarantine/object", true, "actor", "acme", "request", "key")
			},
		},
		{
			"restore", "quarantine_restore",
			map[string]string{"path": "/quarantine/object", "force_reprocess": "false", "actor_id": "actor", "tenant_id": "acme"},
			func(q *RedisQueue) (string, error) {
				return q.EnqueueQuarantineRestore(t.Context(), "/quarantine/object", false, "actor", "acme", "request", "")
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var published TaskPayload
			q := unitQueue(t, func(_ context.Context, cmd redis.Cmder) error {
				if cmd.Name() == "llen" {
					cmd.(*redis.IntCmd).SetVal(1)
					return nil
				}
				args := cmd.Args()
				if cmd.Name() != "evalsha" {
					t.Fatalf("mutation bypassed publication script: %v", args)
				}
				keys := args[2].(int)
				if err := json.Unmarshal(args[4+keys].([]byte), &published); err != nil {
					t.Fatal(err)
				}
				wantKeys := []any{"tasks", "task:" + published.ID}
				if key := tc.params["idempotency_key"]; key != "" {
					wantKeys = append(wantKeys, "task:idempotency:"+key)
				}
				if !reflect.DeepEqual(args[3:3+keys], wantKeys) || args[3+keys] != published.ID {
					t.Fatalf("incorrect publication keys/ID: %v", args)
				}
				checkQueuedStatus(t, args[5+keys].([]byte), published.ID)
				cmd.(*redis.Cmd).SetVal(published.ID)
				return nil
			})
			id, err := tc.enqueue(q)
			if err != nil || published.ID != id || published.Type != tc.taskType {
				t.Fatalf("mutation ID=%q error=%v payload=%+v", id, err, published)
			}
			if raw, err := hex.DecodeString(strings.TrimPrefix(id, "task-")); err != nil || len(raw) != 8 || !strings.HasPrefix(id, "task-") {
				t.Fatalf("invalid task ID %q: %v", id, err)
			}
			enqueued, err := strconv.ParseInt(published.Params["enqueued_at_unix_nano"], 10, 64)
			if err != nil || enqueued <= 0 {
				t.Fatalf("invalid enqueue timestamp: %v", err)
			}
			delete(published.Params, "enqueued_at_unix_nano")
			want := map[string]string{"correlation_id": "request", "request_id": "request"}
			maps.Copy(want, tc.params)
			if !reflect.DeepEqual(published.Params, want) {
				t.Fatalf("params=%v want %v", published.Params, want)
			}
			requireQueueMetrics(t, "fileengine_tasks_enqueued_total 1", `fileengine_task_status_transitions_total{status="queued"} 1`)
		})
	}
}

func TestRedisQueueDuplicateDoesNotCountAsEnqueue(t *testing.T) {
	q := unitQueue(t, func(_ context.Context, cmd redis.Cmder) error {
		if cmd.Name() != "evalsha" {
			t.Fatalf("duplicate caused another Redis command: %v", cmd.Args())
		}
		cmd.(*redis.Cmd).SetVal("original-task")
		return nil
	})
	id, err := q.EnqueueGovernedDelete(t.Context(), "/object", "actor", "acme", "request", "key")
	if err != nil || id != "original-task" {
		t.Fatalf("duplicate ID=%q error=%v", id, err)
	}
	requireQueueMetrics(t, "fileengine_tasks_enqueued_total 0", "fileengine_queue_backpressure_rejections_total 0")
	if strings.Contains(observability.DefaultMetrics.SnapshotPrometheus(), `fileengine_task_status_transitions_total{status="queued"}`) {
		t.Fatal("duplicate recorded a new queued transition")
	}
}

func TestRedisQueueEnqueueFailurePreservesCause(t *testing.T) {
	rejected := errors.New("Redis rejected write")
	for _, mutation := range []bool{false, true} {
		t.Run(strconv.FormatBool(mutation), func(t *testing.T) {
			q := unitQueue(t, func(_ context.Context, cmd redis.Cmder) error {
				if cmd.Name() != "rpush" && cmd.Name() != "evalsha" {
					t.Fatalf("failed enqueue observed depth: %v", cmd.Args())
				}
				return rejected
			})
			var err error
			if mutation {
				var id string
				id, err = q.EnqueueGovernedDelete(t.Context(), "/object", "actor", "acme", "request", "key")
				if id != "" {
					t.Errorf("failed enqueue returned task ID %q", id)
				}
			} else {
				err = q.Enqueue(t.Context(), &TaskPayload{ID: "task-rejected", Type: "test"})
			}
			if !errors.Is(err, ErrQueueUnavailable) || !errors.Is(err, rejected) {
				t.Fatalf("backpressure error lost classification or cause: %v", err)
			}
			requireQueueMetrics(t, "fileengine_tasks_enqueued_total 0", "fileengine_queue_backpressure_rejections_total 1")
		})
	}
}

func TestRedisQueueEnqueueAndDepthObservation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		depth int64
		err   error
		alert bool
	}{
		{"below-threshold", 2, nil, false},
		{"at-threshold", 100, nil, true},
		{"depth-unavailable", 0, errors.New("LLEN unavailable"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			previous, flags := log.Writer(), log.Flags()
			log.SetOutput(&output)
			log.SetFlags(0)
			t.Cleanup(func() { log.SetOutput(previous); log.SetFlags(flags) })
			payload := &TaskPayload{ID: "task-enqueue", Type: "test", Params: map[string]string{"correlation_id": "request"}}
			q := unitQueue(t, func(_ context.Context, cmd redis.Cmder) error {
				switch cmd.Name() {
				case "rpush":
					args := cmd.Args()
					var got TaskPayload
					if args[1] != "tasks" || len(args) != 3 {
						t.Fatalf("unexpected enqueue command: %v", args)
					}
					if err := json.Unmarshal([]byte(args[2].(string)), &got); err != nil || !reflect.DeepEqual(&got, payload) {
						t.Fatalf("incorrect queued payload: %+v error=%v", got, err)
					}
					cmd.(*redis.IntCmd).SetVal(1)
				case "llen":
					cmd.(*redis.IntCmd).SetVal(tc.depth)
					return tc.err
				default:
					t.Fatalf("unexpected command: %v", cmd.Args())
				}
				return nil
			})
			if err := q.Enqueue(t.Context(), payload); err != nil {
				t.Fatalf("depth observation changed successful enqueue outcome: %v", err)
			}
			requireQueueMetrics(t, "fileengine_tasks_enqueued_total 1", "fileengine_queue_depth "+strconv.FormatInt(tc.depth, 10))
			if tc.alert {
				var event map[string]any
				if err := json.Unmarshal(output.Bytes(), &event); err != nil {
					t.Fatal(err)
				}
				if event["event"] != "queue.depth.alert" || event["task_id"] != payload.ID || event["correlation_id"] != "request" || event["request_id"] != "request" || event["queue_depth"] != float64(tc.depth) {
					t.Fatalf("incomplete queue alert: %v", event)
				}
			} else if output.Len() != 0 {
				t.Fatalf("unexpected queue alert: %s", &output)
			}
		})
	}
}
