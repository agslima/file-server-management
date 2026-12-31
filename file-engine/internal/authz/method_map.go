package authz

import (
	"github.com/agslima/file-server-management/file-engine/internal/auth"
	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

type rpcScope uint8

const (
	tenantRPC rpcScope = iota + 1
	authenticatedRPC
)

type rpcPolicy struct {
	scope        rpcScope
	permission   auth.Permission
	serverStream bool
}

// The interceptor checks the path permission. Tenant handlers must additionally
// resolve server-owned membership before a protected effect. GetTaskStatus
// additionally checks persisted ownership and current membership in its handler.
// Unimplemented RPCs retain their existing checks.
var rpcPolicies = map[string]rpcPolicy{
	pb.FileEngine_CreateFolder_FullMethodName:   {tenantRPC, auth.PermWrite, false},
	pb.FileEngine_ListObjects_FullMethodName:    {tenantRPC, auth.PermList, false},
	pb.FileEngine_UploadObject_FullMethodName:   {tenantRPC, auth.PermWrite, false},
	pb.FileEngine_DownloadObject_FullMethodName: {tenantRPC, auth.PermRead, true},
	pb.FileEngine_InitiateUpload_FullMethodName: {authenticatedRPC, auth.PermWrite, false},
	pb.FileEngine_CompleteUpload_FullMethodName: {authenticatedRPC, auth.PermWrite, false},
	pb.FileEngine_GetTaskStatus_FullMethodName:  {authenticatedRPC, auth.PermRead, false},
	pb.FileEngine_GetTask_FullMethodName:        {authenticatedRPC, auth.PermRead, false},
}

func (p rpcPolicy) valid(stream bool) bool {
	if p.serverStream != stream || (p.scope != authenticatedRPC && p.scope != tenantRPC) {
		return false
	}
	switch p.permission {
	case auth.PermRead, auth.PermWrite, auth.PermList, auth.PermDelete:
		return true
	default:
		return false
	}
}
