# Setup & Developer Onboarding

This guide is the canonical setup reference for local development.

## Canonical startup paths

- **Baseline validation (supported):** run `./file-engine/scripts/dev.sh` from repository root.
- **File Engine local run (scaffold-level):** run Redis/Postgres in Docker, then run API/worker locally for debugging.
- **Primary compose entry point:** use repository-root `docker-compose.yml`.

---

## 1) Baseline validation (recommended)

From repository root:

```bash
./file-engine/scripts/dev.sh
```

This is the primary baseline-validated quickstart (see `docs/capability-ledger.md`, `CL-007`).

### One-command onboarding (new contributor fast path)

From repository root:

```bash
make bootstrap && make demo
```

This runs docs generation + architecture conformance + doc drift checks, then runs a deterministic demo narrative and prints evidence links.

---

## 2) File Engine local run (scaffold-level)

### Start dependencies

```bash
cd file-engine
docker compose up -d redis postgres
```

### Configure environment

```bash
export REDIS_ADDR="localhost:6379"
export POSTGRES_DSN="postgres://fileengine:fileengine@localhost:5432/fileengine?sslmode=disable"
export STORAGE_BACKEND="local"
export FILE_BASE_ROOT="$PWD/data"
export JWT_SECRET="dev-secret"
export TENANT_MEMBERSHIPS="dev-admin=dev-tenant"
# Explicit local simulation only; the stub does not inspect bytes.
export ENV_PROFILE="dev"
export MALWARE_SCANNER_TYPE="stub"
export UPLOAD_REQUIRE_CLEAN_SCAN="true"
# Optional governance policy (quota/retention/legal-hold/lifecycle):
# export GOVERNANCE_POLICY_FILE="$PWD/config/governance-policy.example.json"
```

### Apply migrations

```bash
go run ./cmd/migrate
```

### Run API + worker (separate terminals)

API terminal:

```bash
cd file-engine && go run ./cmd/file-engine
```

Worker terminal:

```bash
cd file-engine && go run ./cmd/worker
```

Dev JWT (HS256 with `JWT_SECRET=dev-secret`, `sub=dev-admin`, `roles=["admin"]`):

```bash
export JWT="eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiJkZXYtYWRtaW4iLCJyb2xlcyI6WyJhZG1pbiJdLCJleHAiOjQxMDI0NDQ4MDB9.Y-JdrUO96XS3odOeBWtYSIjPwR7z7g7IytvBLxTbCus"
```

Note: HTTP/JSON via gRPC-Gateway is baseline for `CreateFolder`, `GetTaskStatus`, and the upload lifecycle routes (`/v1/uploads:initiate`, `/v1/uploads/{uploadId}:chunk`, `/v1/uploads/{uploadId}:complete`) via `CL-047`. `chunk` and `complete` require auth at the File Engine boundary. Use this path for debugging beyond baseline behavior.

---

## 3) Full stack quickstart (experimental)

From repository root:

```bash
docker compose up --build
```

The root Compose stack intentionally selects the simulated scanner for deterministic local/CI tests. It is not a production deployment. See [Deployment profiles](deployment-profiles.md) for the real scanner configuration and limitations.

This path is useful to validate container builds, but it is **not** a baseline-validated runtime. Use the baseline validation or File Engine local run for reproducible checks.

### OIDC profile (Keycloak) for enterprise identity testing

Use compose profile `oidc` to start a local IdP and validate JWT->actor normalization while still enforcing tenant access from server-side DB mappings:

```bash
docker compose --profile oidc up --build -d keycloak postgres redis file-engine file-engine-worker
```

Keycloak URL: `http://localhost:8082` (admin/admin). Realm import: `infra/keycloak/dev-realm.json`.

Run `./scripts/e2e/run_oidc_profile.sh` for the disposable caller-identity acceptance
fixture, including Laravel in `stage` mode. This runner requires local OpenSSL
and the repository Go toolchain (`go` and `gofmt`) to compile its live SDK
contract before starting the services. Run only on an isolated disposable
runner with the default localhost ports 50051, 8080, 8081 and 8082; the runner
removes its Compose volumes on exit. It generates a temporary CA and server certificate for the File Engine
TLS sidecar, mounts the CA into Laravel, and removes the certificates with the
fixture on exit. Its upload checks send 2 MiB and 20 MiB chunks through HTTPS
and require rejection above 20 MiB; demo authentication remains disabled by the
stage policy even when the fixture sets the demo flag.

Identity lifecycle helpers:

```bash
./file-engine/scripts/seed_identity.sh
TOKEN='<admin-access-token>' ./file-engine/scripts/export_access_review.sh
TOKEN='<admin-access-token>' REPORT_MONTH='<YYYY-MM>' ./file-engine/scripts/generate_monthly_access_review_report.sh
```

### Observability profile (OTEL collector + Jaeger)

Start observability stack and core services:

```bash
docker compose --profile observability up --build -d otel-collector jaeger redis postgres file-engine file-engine-worker backend
```

Quick checks:

```bash
./scripts/wait-for-http.sh http://localhost:8080/metrics 120
./scripts/wait-for-http.sh http://localhost:16686 120
./scripts/drills/observability_incident_drill.sh
```

---

## 4) Notes on alternate compose files

- `file-engine/docker-compose.yml` is a compatibility mirror for file-engine-local workflows; the canonical source is root `docker-compose.yml`.
