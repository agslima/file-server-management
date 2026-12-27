package handlers

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	localstorage "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	"github.com/agslima/file-server-management/file-engine/internal/auth"
	"github.com/agslima/file-server-management/file-engine/internal/services"
	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

// The second reader starts only after the first chunk has reached the file.
type publicationBarrier struct {
	ready  chan struct{}
	resume chan struct{}
}

func (b publicationBarrier) Read([]byte) (int, error) {
	close(b.ready)
	<-b.resume
	return 0, io.EOF
}

func TestLocalPublicationRespectsDestinationDeny(t *testing.T) {
	const dir = "/tenants/acme/projects"
	const target = dir + "/private.txt"
	root := t.TempDir()
	st := localstorage.New(root)
	acl := auth.NewInMemoryACLStore()
	ctx := auth.WithAuthContext(t.Context(), auth.AuthContext{UserID: "alice", Roles: []string{"viewer"}})
	if err := acl.SetACL(ctx, auth.ACL{Path: target, PrincipalID: "user:alice", Permissions: map[auth.Permission]bool{auth.PermRead: false}}); err != nil {
		t.Fatal(err)
	}
	h := NewGRPCHandler(&fakeTaskQueue{}, services.NewObjectService(st), nil, acl, tenantResolverForTests(), nil, nil)
	download := func(path string) error {
		return h.DownloadObject(&pb.DownloadObjectRequest{Path: path}, &fakeDownloadStream{ctx: ctx})
	}
	if err := st.AtomicWrite(ctx, dir+"/.tmp-user", bytes.NewBufferString("public")); err != nil {
		t.Fatal(err)
	}
	if err := download(dir + "/.tmp-user"); err != nil {
		t.Fatalf("sibling read: %v", err)
	}
	barrier := publicationBarrier{make(chan struct{}), make(chan struct{})}
	done := make(chan error, 1)
	go func() {
		done <- st.AtomicWrite(ctx, target, io.MultiReader(bytes.NewBufferString("private"), barrier, bytes.NewBufferString(" tail")))
	}()
	select {
	case <-barrier.ready:
	case err := <-done:
		t.Fatalf("write ended before barrier: %v", err)
	case <-time.After(5 * time.Second):
		close(barrier.resume)
		t.Fatal("write stalled")
	}
	items, err := h.ListObjects(ctx, &pb.ListObjectsRequest{Prefix: dir})
	if err != nil || len(items.Items) != 1 || items.Items[0].Path != dir+"/.tmp-user" {
		t.Errorf("unexpected directory contents during publication: %v, %v", items, err)
	}
	entries, err := os.ReadDir(filepath.Join(root, dir))
	if err != nil {
		t.Error(err)
	}
	for _, entry := range entries {
		if entry.Name() != ".tmp-user" && download(dir+"/"+entry.Name()) == nil {
			t.Error("viewer could download in-flight private bytes under a sibling name")
		}
	}
	close(barrier.resume)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := download(target); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("destination deny: %v", err)
	}
}
