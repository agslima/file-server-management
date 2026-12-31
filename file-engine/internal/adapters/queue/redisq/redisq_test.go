package redisq

import (
	"context"
	"encoding/json"
	"os"
	"sync"
	"testing"

	"github.com/redis/go-redis/v9"

	"github.com/agslima/file-server-management/file-engine/internal/auth"
)

// Run against an isolated test Redis with no other producers or workers.
func testQueue(t *testing.T) *RedisQueue {
	t.Helper()
	addr := os.Getenv("REDIS_TEST_ADDR")
	if addr == "" {
		t.Skip("set REDIS_TEST_ADDR to a disposable Redis instance")
	}
	client := redis.NewClient(&redis.Options{Addr: addr})
	t.Cleanup(func() { _ = client.Close() })
	if n, err := client.Exists(t.Context(), "tasks").Result(); err != nil || n != 0 {
		t.Fatalf("expected empty test queue, exists=%d err=%v", n, err)
	}
	return NewRedisQueue(client)
}

type workerHook struct{ run func() }

func (h workerHook) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h workerHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func (h workerHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		err := next(ctx, cmd)
		// Queue depth is observed after publication but before the producer returns.
		if err == nil && cmd.Name() == "llen" {
			h.run()
		}
		return err
	}
}

func TestFastWorkerStatusSurvivesEnqueue(t *testing.T) {
	q := testQueue(t)
	ctx := t.Context()
	q.client.AddHook(workerHook{run: func() {
		raw, err := q.client.LPop(ctx, "tasks").Bytes()
		if err != nil {
			t.Fatal(err)
		}
		var task TaskPayload
		if err := json.Unmarshal(raw, &task); err != nil {
			t.Fatal(err)
		}
		initial, err := q.GetStatus(ctx, task.ID)
		if err != nil || initial.Status != "queued" || initial.CorrelationID != "corr" {
			t.Errorf("status at dequeue = %+v, err=%v", initial, err)
		}
		if err := q.Complete(ctx, task.ID, "success", "corr", "done"); err != nil {
			t.Fatal(err)
		}
	}})
	id, err := q.EnqueueCreateFolder(ctx, "parent", "folder", "actor", "corr")
	if err != nil {
		t.Fatal(err)
	}
	status, err := q.GetStatus(ctx, id)
	if err != nil || status.Status != "success" || status.Message != "done" {
		t.Fatalf("status after enqueue = %+v, err=%v", status, err)
	}
}

func TestDuplicateDoesNotResetFailedMutation(t *testing.T) {
	q := testQueue(t)
	ctx := t.Context()
	key := newID()
	enqueue := func() string {
		t.Helper()
		id, err := q.EnqueueGovernedDelete(ctx, "/a", "actor", "tenant", "corr", key)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	id := enqueue()
	if err := q.client.LPop(ctx, "tasks").Err(); err != nil {
		t.Fatal(err)
	}
	if err := q.Complete(ctx, id, "failed", "corr", "denied"); err != nil {
		t.Fatal(err)
	}
	if got := enqueue(); got != id {
		t.Fatalf("duplicate ID = %s, want %s", got, id)
	}
	status, err := q.GetStatus(ctx, id)
	if err != nil || status.Status != "failed" || status.Message != "denied" {
		t.Fatalf("status after retry = %+v, err=%v", status, err)
	}
	if n, err := q.client.LLen(ctx, "tasks").Result(); err != nil || n != 0 {
		t.Fatalf("unexpected retry queue depth %d, err=%v", n, err)
	}
}

func TestRejectedPublicationLeavesNoStatusOrClaim(t *testing.T) {
	q := testQueue(t)
	ctx := t.Context()
	id := newID()
	keys := []string{"invalid-queue:" + id, "task:" + id, "task:idempotency:" + id}
	if err := q.client.Set(ctx, keys[0], "not a list", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := publishMutation.Run(ctx, q.client, keys, id, "payload", "queued").Err(); err == nil {
		t.Fatal("expected wrong-type failure")
	}
	if n, err := q.client.Exists(ctx, keys[1:]...).Result(); err != nil || n != 0 {
		t.Fatalf("unexpected keys after failed publication: %d, err=%v", n, err)
	}
}

// Capture the published payload at the Redis command boundary.
type capturePublication struct{ task *TaskPayload }

func (h *capturePublication) DialHook(next redis.DialHook) redis.DialHook { return next }

func (h *capturePublication) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return next
}

func (h *capturePublication) ProcessHook(_ redis.ProcessHook) redis.ProcessHook {
	return func(_ context.Context, cmd redis.Cmder) error {
		if cmd.Name() == "llen" {
			cmd.(*redis.IntCmd).SetVal(1)
			return nil
		}
		args := cmd.Args()
		if err := json.Unmarshal(args[6].([]byte), &h.task); err != nil {
			return err
		}
		cmd.(*redis.Cmd).SetVal(h.task.ID)
		return nil
	}
}

func TestCreateFolderCarriesCallerIdentity(t *testing.T) {
	for _, tc := range []struct{ parent, folder, tenant string }{
		{"/tenants/acme/docs", "report", "acme"},
		{"/tenants", "acme", "acme"},
		{"tenants", "acme", "acme"},
		{"legacy", "report", ""},
	} {
		t.Run(tc.parent+"/"+tc.folder, func(t *testing.T) {
			parent := tc.parent
			client := redis.NewClient(&redis.Options{Addr: "unused"})
			defer func() { _ = client.Close() }()
			hook := &capturePublication{}
			client.AddHook(hook)
			id, err := NewRedisQueue(client).EnqueueCreateFolder(t.Context(), parent, tc.folder, "alice", "request")
			if err != nil {
				t.Fatal(err)
			}
			p := hook.task
			if p.ID != id || p.Type != "create_folder" || p.Params["actor_id"] != "alice" || p.Params["by"] != "alice" || p.Params["parent"] != parent {
				t.Fatalf("incorrect published identity: %+v", p)
			}
			wantTenant := tc.tenant
			if p.Params["tenant_id"] != wantTenant {
				t.Fatalf("tenant = %q, want %q", p.Params["tenant_id"], wantTenant)
			}
		})
	}
}

func TestTaskOwnershipRedis(t *testing.T) {
	q := testQueue(t)
	ctx := t.Context()
	caller := auth.WithAuthContext(ctx, auth.AuthContext{UserID: "alice", ActorID: "actor"})
	peer := auth.WithAuthContext(ctx, auth.AuthContext{UserID: "bob", ActorID: "actor"})
	key := newID()
	for _, tc := range []struct {
		name    string
		enqueue func(context.Context) (string, error)
	}{
		{"folder", func(c context.Context) (string, error) {
			return q.EnqueueCreateFolder(c, "/tenants/acme", "folder", "actor", "corr")
		}},
		{"move", func(c context.Context) (string, error) {
			return q.EnqueueObjectMove(c, "/tenants/acme/a", "/tenants/acme/b", "actor", "acme", "corr", key+"move")
		}},
		{"delete", func(c context.Context) (string, error) {
			return q.EnqueueGovernedDelete(c, "/tenants/acme/a", "actor", "acme", "corr", key+"delete")
		}},
		{"restore", func(c context.Context) (string, error) {
			return q.EnqueueQuarantineRestore(c, "/tenants/acme/a", false, "actor", "acme", "corr", key+"restore")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id, err := tc.enqueue(caller)
			if err != nil {
				t.Fatal(err)
			}
			check := func(want string) {
				t.Helper()
				st, err := q.GetStatus(ctx, id)
				if err != nil || st.Status != want || st.OwnerUserID != "alice" || st.OwnerActorID != "actor" || st.TenantID != "acme" {
					t.Fatalf("status = %+v, err = %v, want %s with original owner", st, err, want)
				}
			}
			check("queued")
			if _, err := q.Pop(ctx); err != nil {
				t.Fatal(err)
			}
			if err := q.SetStatus(ctx, id, "running", "corr", "working"); err != nil {
				t.Fatal(err)
			}
			check("running")
			// Competing updates cannot drop or transfer the owner.
			var wg sync.WaitGroup
			for range 8 {
				wg.Go(func() {
					if err := q.SetStatus(ctx, id, "running", "corr", "working"); err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
			check("running")
			if err := q.Complete(ctx, id, "failed", "corr", "private failure"); err != nil {
				t.Fatal(err)
			}
			check("failed")
			if tc.name != "folder" {
				duplicate, err := tc.enqueue(peer)
				if err != nil || duplicate != id {
					t.Fatalf("duplicate = %s, err = %v", duplicate, err)
				}
				check("failed")
			}
		})
	}
	for _, raw := range []string{
		"running",
		"{",
		`{"status":"queued","owner_user_id":"alice","owner_actor_id":"actor","tenant_id":"acme"}`,
		`{"task_id":"wrong","status":"queued","owner_user_id":"alice","owner_actor_id":"actor","tenant_id":"acme"}`,
		`{"task_id":"task-legacy","owner_user_id":"alice","owner_actor_id":"actor","tenant_id":"acme"}`,
		`{"task_id":"task-legacy","status":"queued","owner_user_id":"alice","owner_actor_id":42,"tenant_id":"acme"}`,
	} {
		const id = "task-legacy"
		if err := q.client.Set(ctx, "task:"+id, raw, 0).Err(); err != nil {
			t.Fatal(err)
		}
		if err := q.Complete(caller, id, "success", "corr", "done"); err != nil {
			t.Fatal(err)
		}
		st, err := q.GetStatus(ctx, id)
		if err != nil || st.OwnerUserID != "" || st.OwnerActorID != "" || st.TenantID != "" {
			t.Fatalf("legacy status acquired owner: %+v, %v", st, err)
		}
	}
	// A caller context cannot manufacture ownership from another actor's payload.
	id, err := q.EnqueueCreateFolder(caller, "/tenants/acme", "folder", "forged", "corr")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Pop(ctx); err != nil {
		t.Fatal(err)
	}
	st, err := q.GetStatus(ctx, id)
	if err != nil || st.OwnerUserID != "" {
		t.Fatalf("mismatched enqueue acquired owner: %+v, %v", st, err)
	}
}
