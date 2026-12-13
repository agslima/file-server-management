package proto_test

import (
	"testing"

	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/proto"
)

func TestRPCsHaveHTTPAnnotations(t *testing.T) {
	services := pb.File_fileengine_proto.Services()
	for s := 0; s < services.Len(); s++ {
		svc := services.Get(s)
		for m := 0; m < svc.Methods().Len(); m++ {
			method := svc.Methods().Get(m)
			opts := method.Options()
			if !proto.HasExtension(opts, annotations.E_Http) {
				t.Errorf("RPC %s.%s is missing google.api.http annotation", svc.Name(), method.Name())
				continue
			}

			httpRule, ok := proto.GetExtension(opts, annotations.E_Http).(*annotations.HttpRule)
			if !ok || httpRule == nil || httpRule.Pattern == nil {
				t.Errorf("RPC %s.%s has an invalid or empty HttpRule pattern", svc.Name(), method.Name())
			}
		}
	}
}
