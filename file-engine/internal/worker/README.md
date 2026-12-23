# Legacy worker integration with LocalFs

Docker Compose builds `cmd/worker`, which imports `internal/app/tasks`. Both
workers consume the Redis list `tasks`. Keep the example below off the runtime
queue. The two processors expect different parameters.

| Task or record | Legacy worker | Runtime worker |
| --- | --- | --- |
| `create_folder` | `path`, `folder` | `parent`, `name` |
| `complete_upload` | Moves a temporary file | No matching processor case |
| `task:<id>` | Plain status string | JSON status with correlation ID and message. The reader also accepts plain strings. |

The [runtime worker tests](../app/tasks/worker_test.go) use the same two
`TestWorkerStart` names as the legacy suite. They check cancellation during
queue retry and shutdown after a terminal status. These tests use a fake queue
and cannot establish compatibility with deployed producers or pending jobs.

Before retirement, inventory producers, consumers and pending jobs for each
deployment. If legacy traffic exists, pause those producers and isolate the
backlog. Reconcile in-flight effects and verify tenant ownership, authorization,
path confinement and audit records before migrating jobs through supported
operations. Never replay a legacy upload as a direct move around scan checks.
Keep the previous deployment and isolated queue available for rollback until
statuses and effects reconcile. Resume only compatible producers and consumers.

- The worker connects to Redis, pops tasks from 'tasks' list, and processes using FSProcessor.
- Configure environment variables:
  - REDIS_ADDR (default: localhost:6379)
  - FILE_BASE_ROOT (default: /mnt/files)
- Example task (JSON pushed to Redis 'tasks'):

```json
  {
    "id":"tsk1","type":"create_folder","params":
      {
        "path":"projects/demo","folder":"newfolder"
      }
  }
  ```
