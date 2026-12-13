package proto_test

import (
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"

	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

// TestFileEngineProtoDescriptors verifies that the compiled protobuf descriptors
// are properly registered, non-empty, and contain expected RPC definitions.
func TestFileEngineProtoDescriptors(t *testing.T) {
	fileDesc := pb.File_fileengine_proto
	if fileDesc == nil {
		t.Fatal("expected File_fileengine_proto descriptor to be initialized")
	}

	services := fileDesc.Services()
	if services.Len() == 0 {
		t.Fatal("expected at least one gRPC service definition in fileengine.proto")
	}

	svc := services.Get(0)
	if svc.Methods().Len() == 0 {
		t.Fatalf("service %s has no RPC methods defined", svc.Name())
	}

	// Ensure every RPC request and response message has valid field descriptors
	// and no duplicate field numbers.
	for i := 0; i < svc.Methods().Len(); i++ {
		method := svc.Methods().Get(i)
		assertValidMessage(t, method.Input())
		assertValidMessage(t, method.Output())
	}
}

func assertValidMessage(t *testing.T, msg protoreflect.MessageDescriptor) {
	t.Helper()
	if msg == nil {
		t.Fatal("encountered nil message descriptor")
	}

	seenNumbers := make(map[protoreflect.FieldNumber]string)
	fields := msg.Fields()
	for i := 0; i < fields.Len(); i++ {
		f := fields.Get(i)
		if prev, exists := seenNumbers[f.Number()]; exists {
			t.Errorf("message %s reuses field number %d (%s and %s)", msg.FullName(), f.Number(), prev, f.Name())
		}
		seenNumbers[f.Number()] = string(f.Name())
	}
}
