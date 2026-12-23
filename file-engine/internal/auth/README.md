# Auth

## JWT

See `docs/JWT_INTEGRATION.md` for HTTP middleware and gRPC interceptor.

## PostgreSQL verification

Set `FILEENGINE_TEST_POSTGRES_DSN` to a disposable PostgreSQL database with
permission to create temporary tables. From `file-engine/`, run

```bash
go test -count=1 -v ./internal/auth ./tests/integration -run '^TestPostgres'
gremlins unleash ./internal/auth --workers=2 --timeout-min=15s --output=/tmp/auth-mutations.json
```

The database tests use a session-local temporary schema. Without the DSN,
the live database cases skip and the mutation run omits their coverage.
Check the verbose test output for skips before comparing advisory results.

The [auth mutation pilot report](../../../docs/evidence/mutation_pilot_report_internal_auth.md)
records the PostgreSQL-backed runs, the three equivalent mutations and the
checks used to confirm behavior after simplifying the code.
