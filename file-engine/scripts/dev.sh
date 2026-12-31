#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" >/dev/null 2>&1 && pwd)"
REPO_ROOT="$(cd -- "$SCRIPT_DIR/../.." >/dev/null 2>&1 && pwd)"

cd "$REPO_ROOT/file-engine"

echo "[dev] validating canonical proto mirror"
cmp api/proto/fileengine.proto proto/fileengine.proto

echo "[dev] running baseline module tests"
go test ./internal/config ./internal/logger ./internal/app/tasks -v

echo "[dev] running fail-closed scanner configuration tests"
go test ./internal/adapters/security ./internal/di -run "TestBuildMalwareScannerFromEnv|TestBuildRequiredUploadScanner" -v

echo "[dev] running upload content identity binding tests"
go test ./internal/services -run TestContentIdentityBinding -v
go test ./internal/adapters/security -run "TestClamAVScannerReturnsCleanAndInfected|TestClamAVRejectsMalformedStreamVerdicts" -v
go test ./tests/integration -run TestUploadRealScannerIntegrationEmitsMetricsAndLogs -v

echo "[dev] running CreateFolder auth + task status handler tests"
go test ./internal/handlers -run "TestCreateFolderRequiresAuthContext|TestCreateFolderRejectsNonTenantPath|TestCreateFolderRejectsUnauthorizedTenant|TestCreateFolderEnqueuesWithCorrelationAndActorFallback|TestGetTaskStatusRequiresAuthAndReturnsPersistedStatus" -v

echo "[dev] running ListObjects handler test"
go test ./internal/handlers -run TestListObjectsReturnsEntries -v

echo "[dev] running authz precedence + path normalization tests"
go test ./internal/auth -run "TestRBACFallback|TestUserACLOverridesRBAC|TestACLPathInheritance|TestUserDenyPrecedesRoleAllowAndRBAC|TestRoleDenyPrecedesRoleAllowAtSamePath|TestClosestPathACLWinsBeforeParentACLs|TestUserACLPrecedenceOnSamePath|TestUserACLWithoutPermissionFallsThroughToRoleACL" -v
go test ./internal/authz -run "TestExtractPathNormalizesCreateFolder|TestExtractPathRejectsTraversal|TestExtractPathRejectsWhitespaceSegment|TestNormalizePathHandlesWindowsAndWhitespace|TestNormalizePathRejectsWhitespaceSegment|TestNormalizePathAcceptsValidControlPath|TestNormalizePathAllowsDotContainingNames|TestTenantFromPath|TestTenantFromPathRejectsNonTenantRoot|TestTenantFromPathRejectsWhitespaceSegment|TestGRPCAuthZInterceptorListObjects" -v

echo "[dev] running authz/security fuzz seed corpus"
go test ./internal/authz ./internal/security

echo "[dev] running async folder flow integration test"
go test ./tests/integration -run TestAsyncCreateFolderFlow -v

echo "[dev] running HTTP handler + gateway tests"
go test ./internal/server -run "TestHandleDownloadNormalizesPath|TestHandleDownloadRejectsTraversal|TestHandleDownloadMembership|TestGatewayCreateFolderAndGetTaskStatusRoutes|TestGatewayCreateFolderDenialContract" -v

echo "[dev] checking tenant-scoped downloads before storage access"
go test ./internal/handlers -run "TestListObjectsReturnsEntries|TestListObjectsRequiresAuthContext|TestListObjectsRejectsUnauthorizedTenant|TestDownloadObjectRejectsUnauthorizedTenant|TestDownloadAuditLateFailure" -v
go test ./internal/adapters/storage/local -run TestLocalStorageListMetadata -v
go test ./internal/authz -run "TestGRPCAuthZInterceptorListObjects" -v
go test -tags integration_authz ./tests/integration -run "TestReadListBehaviorAndAuthzRejection|TestDownloadMembershipBeforeOpen" -v

echo "[dev] checking authorization dispatch"
go test ./internal/auth ./internal/authz ./internal/server -run 'TestRoutePolicy|TestGRPCAuthZ|TestDownloadStreamRejectionAudit' -count=1 -v
go test -tags integration_authz ./tests/integration -run TestRoutePolicyUnmappedRPCs -count=1 -v

echo "[dev] checking recovery authorization and guarded stage cleanup"
go test ./internal/server -run 'TestAdminPublicationReconciliation|TestAdminDurableStageRecovery|TestUploadLifecycleEndpointsCleanAndDirty|TestUploadChunkAndCompleteRequireAuthorization|TestCompatibilityUploadLifecycleGolden' -count=1 -v
go test ./internal/services -run 'TestStageOwner|TestTerminalStageSweep|TestDiscardInfectedStageDuringRestore|TestSweepRejectsUnownedStage|TestSweepPreservesUncertainRestore|TestReconciliation|TestPublicationProcessRestart' -count=1 -v

go test ./tests/integration -run '^TestRecoveryDecisionReopen$' -count=1 -v

echo "[dev] checking resumable session capacity and completion"
go test ./internal/services -run 'TestSessionCapacity|TestStageCapacity' -count=1 -v
go test ./internal/server -run 'TestUploadInitiateIdempotencyAndCompleteReplay|TestUploadCompletionCapacity' -count=1 -v

go test ./tests/integration -run '^TestSessionCapacityDuringScan$' -count=1 -v

go test ./internal/handlers -run TestCreateFolderVerifiedActorRateLimit -count=1 -v

echo "[dev] checking task ownership authorization"
unformatted="$(gofmt -l internal/adapters/queue/redisq/redisq.go internal/adapters/queue/redisq/redisq_test.go internal/adapters/queue/redisq/redisq_unit_test.go internal/authz/method_map.go internal/handlers/grpc_handler.go internal/handlers/grpc_handler_test.go)"
if [[ -n "$unformatted" ]]; then
  printf 'Unformatted task ownership files:\n%s\n' "$unformatted"
  exit 1
fi
go test -race ./internal/handlers -run '^TestTaskStatusOwnership$' -count=1 -v

echo "[dev] all checks passed"
