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
go test ./internal/server -run "TestHandleDownloadNormalizesPath|TestHandleDownloadRejectsTraversal|TestGatewayCreateFolderAndGetTaskStatusRoutes" -v

echo "[dev] validating CL-012"
go test ./internal/handlers -run "TestListObjectsReturnsEntries|TestListObjectsRequiresAuthContext|TestListObjectsRejectsUnauthorizedTenant|TestDownloadObjectRejectsUnauthorizedTenant" -v
go test ./internal/adapters/storage/local -run TestLocalStorageListMetadata -v
go test ./internal/authz -run "TestGRPCAuthZInterceptorListObjects" -v
go test ./internal/server -run "TestHandleDownloadNormalizesPath|TestHandleDownloadRejectsTraversal|TestHandleDownloadMembership" -v
go test -tags integration_authz ./tests/integration -run "TestReadListBehaviorAndAuthzRejection|TestDownloadMembershipBeforeOpen" -v

gofmt -d internal/server/download_http.go internal/server/server.go internal/server/hotpath_bench_test.go internal/server/download_http_test.go tests/integration/read_list_authz_integration_test.go
go test ./internal/server -run '^$' -bench '^BenchmarkHandleDownload$' -benchtime=1x
echo "[dev] all checks passed"
