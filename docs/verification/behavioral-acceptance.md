# Behavioral Acceptance Pilot

[//]: # (owner: Engineering Governance)
[//]: # (review_cadence: Per release)
[//]: # (last_reviewed: 2026-12-17)

## Decision

**Pilot the upload lifecycle as a traceable behavioral acceptance slice; do not add a Go or PHP BDD runtime in Stage 6D.**

The repository already has a real Docker Compose cross-service test (scripts/e2e/upload_lifecycle.sh) and CI job (Upload Lifecycle E2E). Go tests cover the storage and scan-gate effects at the File Engine boundary, while PHP tests cover controller forwarding with fakes. A second BDD runner would currently add another dependency, step-definition layer, and environment/bootstrap path without replacing or materially extending the existing end-to-end execution.

A Gherkin feature is retained as a readable acceptance contract, not presented as an executable test suite. The existing shell E2E and focused Go tests remain the executable evidence. The feature-to-test mapping below is the explicit traceability contract; changes to the workflow must update both the feature and the linked assertions.

## Existing test inventory

| Area | Existing tests / automation | What they establish | Limits relevant to acceptance |
|---|---|---|---|
| Go unit/component | file-engine/internal/handlers/*_test.go, file-engine/internal/authz/*_test.go, file-engine/internal/app/tasks/*_test.go, file-engine/internal/services/*_test.go | Handler behavior, authz/path extraction, worker/task behavior, upload and audit service rules | Usually exercise one Go boundary or service with fakes/in-memory dependencies; not the Laravel-to-File-Engine path. |
| Go integration | file-engine/tests/integration/async_mutation_expansion_integration_test.go, upload_staging_integration_test.go, upload_scan_gate_integration_test.go, upload_real_scanner_integration_test.go, read_list_authz_integration_test.go, audit and worker integration tests | Async mutation, staged publication, clean/dirty scan gate, storage state, audit and worker behavior | Most tests target File Engine internals/services; they do not exercise the Laravel control plane. |
| PHP unit/controller | backend/tests/Unit/ControllersTest.php | Controller validation/response mapping, upload request forwarding, and propagation of a mocked permission denial | FakeFileEngineService means these tests do not prove a real HTTP call or File Engine decision. |
| PHP integration/E2E | backend/tests/Integration/VS001CreateFolderE2ETest.php | Backend create-folder forwarding and task polling against a running Compose stack | Covers VS-001 folder creation, not the upload lifecycle. It can skip when dependencies are unavailable. |
| API contract | file-engine/api/proto/proto_contract_test.go, proto_sync_test.go, wire_compat_test.go; file-engine/api/openapi/fileengine.swagger.json; scripts/check-api-compatibility.sh | RPC inventory, HTTP bindings, proto mirror consistency, generated artifact compatibility, binary/JSON serialization | Contract shape and wire compatibility do not by themselves prove scan-gated business behavior. |
| Cross-service E2E | scripts/e2e/vs001_create_folder.sh, scripts/e2e/upload_lifecycle.sh, scripts/e2e/run_oidc_profile.sh | Real Compose-backed workflows spanning backend and File Engine; upload script exercises clean, dirty, and replay paths | E2E scope is deliberately narrow. The upload script is the selected pilot and is invoked by the Upload Lifecycle E2E job in .github/workflows/ci.yml. |

## Selected slice and acceptance contract

The actor is an API caller using the integration stack's configured File Engine service identity. This pilot does **not** claim to validate interactive end-user login or a general multi-tenant authorization matrix. The fixture tenant is acme; the integration environment must authorize its configured principal for that tenant, and the File Engine upload policy must require a clean scan.

The Gherkin-style contract is acceptance-scenarios/upload-lifecycle.feature. It defines three observable behaviors:

1. **Clean publication:** initiate → upload chunk → complete; successful completion reports a clean scan, and the final object contains the bytes while staging is removed.
2. **Infected denial:** initiate → upload chunk → complete; completion is denied with HTTP 403 and a checked error envelope (code, reason, retryability, tenant, request/correlation IDs, and message); the final path is not published and staged content remains quarantined.
3. **Idempotent replay:** repeating completion with the same upload identifier, idempotency key, and correlation identifier returns the same response body.

### Traceability and executable evidence

| Acceptance behavior | Existing executable evidence | Claim / invariant mapping |
|---|---|---|
| Clean completion through Laravel and File Engine | scripts/e2e/upload_lifecycle.sh (HTTP status and scan_status=clean); file-engine/tests/integration/upload_scan_gate_integration_test.go:TestUploadScanGateCleanPromotesObject (final bytes present, staging removed) | CL-047, supported by CL-025; INV-LIFECYCLE, INV-MUTATION |
| Dirty completion denied | scripts/e2e/upload_lifecycle.sh (HTTP 403; code, reason, retryable flag, tenant, request ID, correlation ID, and message); file-engine/tests/integration/upload_scan_gate_integration_test.go:TestUploadScanGateDirtyPreventsPromotion (final path absent, stage retained) | CL-047, supported by CL-033; INV-LIFECYCLE, INV-MUTATION |
| Same-key completion replay | scripts/e2e/upload_lifecycle.sh (same-key replay; now compares the complete JSON response body using the same request/correlation ID) | CL-047; INV-MUTATION |
| Backend request/response forwarding | backend/tests/Unit/ControllersTest.php:testInitiateAndCompleteUploadEndpoints (fake File Engine service) | Supporting component evidence only; not independent proof of cross-service behavior |

**Reproduction from repository root:**

    docker compose up -d --build redis postgres file-engine file-engine-worker backend
    ./scripts/wait-for-http.sh http://localhost:8080/readyz 120
    ./scripts/wait-for-http.sh http://localhost:8081/healthz 120
    timeout --signal=TERM 180 ./scripts/e2e/upload_lifecycle.sh
    docker compose down -v --remove-orphans

CI executes the same E2E script in .github/workflows/ci.yml under the Upload Lifecycle E2E job for pull requests and pushes that change backend, File Engine, or infrastructure paths. The job has its own Compose project name and cleanup trap. The workflow—not the existence of this document—is the automation evidence.

## BDD tooling assessment

- **Godog (Go):** would make sense if acceptance steps needed to invoke Go-owned test fixtures directly. Here the selected workflow crosses a running Laravel service, HTTP gateway, worker, queue, scanner, and storage. Godog would still need to orchestrate the Compose environment or call the same shell/API harness.
- **Behat (PHP):** would colocate step definitions with the control plane, but the acceptance behavior is not owned by Laravel alone. It would duplicate orchestration currently handled by the existing shell E2E.
- **Decision:** neither runner is adopted in this pilot. Gherkin adds a compact actor/precondition/outcome narrative and stable links to claims/invariants; a new BDD runtime does not add a new observable boundary or meaningful execution capability today.

Reconsider a BDD runner only if several workflows share stable domain-language steps, feature files can be bound to real assertions without a second test implementation, and ownership/versioning of step definitions is clear. Do not create step definitions that merely shell out to the existing script and then report the feature as independently executable.

## Remaining acceptance gaps

- The selected E2E exercises a configured integration service identity and one tenant fixture; it is not an end-user authentication or cross-tenant denial acceptance test. Use the OIDC profile and File Engine authorization tests for those separate claims.
- The dirty-path storage-state assertion currently comes from the focused Go scan-gate integration test, not from the cross-service script. The acceptance slice is therefore a composed evidence set, not one monolithic E2E assertion.
- The replay response is compared exactly in the E2E script after this pilot change; the script uses the same request ID so the response's correlation field is stable.
- The feature file is a reviewed specification, not parsed/executed by CI. CI runs the linked shell and Go tests. A future framework decision must solve a demonstrated maintenance or traceability problem rather than add a ceremonial runner.

## Maintenance rules

1. Keep each scenario bounded to externally observable behavior and explicit failure/denial outcomes.
2. Link every scenario to the exact executable test/script and the narrowest justified claim/invariant IDs.
3. Update the feature and this mapping when executable behavior or test names change.
4. Never treat a feature file, test inventory, or planned mapping as execution evidence.
5. Do not duplicate assertions in PHP and Go solely to make the scenario appear cross-language; test each invariant at the boundary that owns it.
