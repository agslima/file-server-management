package fsadapter

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

func testPrivateKey(t *testing.T) []byte {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(key, "ephemeral test key")
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(block)
}

func TestSftpAuthAndFailClosedConstructor(t *testing.T) {
	key := testPrivateKey(t)
	for _, tc := range []struct {
		name, password, wantError string
		key                       []byte
	}{
		{name: "missing credentials", wantError: "no sftp auth"},
		{name: "password", password: "fixture-password"},
		{name: "private key", key: key},
		{name: "invalid key", key: []byte("not a private key"), wantError: "parse private key"},
		{name: "invalid key does not fall back to password", password: "fixture-password", key: []byte("invalid"), wantError: "parse private key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			auth, err := sftpAuth(tc.password, tc.key)
			if tc.wantError != "" {
				if err == nil || auth != nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("auth=%v, error=%v, want %q", auth, err, tc.wantError)
				}
			} else if err != nil || len(auth) != 1 {
				t.Fatalf("auth methods=%d, error=%v", len(auth), err)
			}
			adapter, err := NewSftpFs("invalid address", "fixture", tc.password, tc.key, "/remote")
			want := tc.wantError
			if want == "" {
				want = "host key verification is not configured"
			}
			if adapter != nil || err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("constructor adapter=%v, error=%v, want %q", adapter, err, want)
			}
		})
	}
	if callback, err := hostKeyCallback(); callback != nil || err == nil {
		t.Fatal("unconfigured host-key verification must fail closed")
	}
}

type sftpHandlers struct {
	base                                            sftp.Handlers
	openErr, writeErr, closeErr, renameErr, statErr bool
	mkdirErr                                        bool
	closed                                          atomic.Int32
	renames                                         chan [2]string
	modes                                           chan uint32
}

func (h *sftpHandlers) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	if h.openErr {
		return nil, sftp.ErrSSHFxPermissionDenied
	}
	w, err := h.base.FilePut.Filewrite(r)
	if err != nil {
		return nil, err
	}
	return &sftpWriter{WriterAt: w, handlers: h}, nil
}

func (h *sftpHandlers) Filecmd(r *sftp.Request) error {
	switch r.Method {
	case "Rename":
		h.renames <- [2]string{r.Filepath, r.Target}
		if h.renameErr {
			return sftp.ErrSSHFxPermissionDenied
		}
	case "Mkdir":
		if h.mkdirErr {
			return sftp.ErrSSHFxPermissionDenied
		}
	case "Setstat":
		if r.AttrFlags().Permissions {
			h.modes <- r.Attributes().Mode
		}
	}
	return h.base.FileCmd.Filecmd(r)
}

func (h *sftpHandlers) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	if h.statErr {
		return nil, sftp.ErrSSHFxPermissionDenied
	}
	return h.base.FileList.Filelist(r)
}

type sftpWriter struct {
	io.WriterAt
	handlers *sftpHandlers
}

func (w *sftpWriter) WriteAt(data []byte, offset int64) (int, error) {
	if w.handlers.writeErr {
		return 0, sftp.ErrSSHFxPermissionDenied
	}
	return w.WriterAt.WriteAt(data, offset)
}

func (w *sftpWriter) Close() error {
	w.handlers.closed.Add(1)
	if w.handlers.closeErr {
		return sftp.ErrSSHFxPermissionDenied
	}
	if closer, ok := w.WriterAt.(io.Closer); ok {
		return closer.Close()
	}
	return nil
}

// Exercise real SFTP frames without changing the constructor's host-key policy.
func newSftpFixture(t *testing.T, h *sftpHandlers) *SftpFs {
	t.Helper()
	h.base = sftp.InMemHandler()
	h.renames = make(chan [2]string, 8)
	h.modes = make(chan uint32, 8)
	local, remote := net.Pipe()
	if err := local.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	server := sftp.NewRequestServer(remote, sftp.Handlers{FileGet: h.base.FileGet, FilePut: h, FileCmd: h, FileList: h})
	done := make(chan error, 1)
	go func() { done <- server.Serve() }()
	t.Cleanup(func() {
		_ = local.Close()
		_ = server.Close()
		select {
		case err := <-done:
			if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				t.Errorf("SFTP server shutdown: %v", err)
			}
		case <-time.After(time.Second):
			t.Error("SFTP server did not stop")
		}
	})
	client, err := sftp.NewClientPipe(local, local)
	if err != nil {
		t.Fatal(err)
	}
	adapter := &SftpFs{client: client, baseRoot: "/"}
	t.Cleanup(adapter.Close)
	return adapter
}

func TestSftpFilesystemOperations(t *testing.T) {
	h := &sftpHandlers{}
	s := newSftpFixture(t, h)
	s.baseRoot = "/remote"
	if got := s.full("docs", "file"); got != "/remote/docs/file" {
		t.Fatalf("full path=%q", got)
	}
	if err := s.CreateFolder(t.Context(), "docs", "nested"); err != nil {
		t.Fatal(err)
	}
	if exists, err := s.Exists("docs", "nested"); !exists || err != nil {
		t.Fatalf("created directory exists=%v, error=%v", exists, err)
	}
	if exists, err := s.Exists("missing"); exists || err != nil {
		t.Fatalf("missing object exists=%v, error=%v", exists, err)
	}
	if err := s.AtomicWriteFile(t.Context(), 0o640, []byte("complete payload"), "docs", "file"); err != nil {
		t.Fatal(err)
	}
	if len(h.renames) != 1 || len(h.modes) != 1 {
		t.Fatal("atomic write did not set permissions and rename exactly once")
	}
	rename := <-h.renames
	if !strings.HasPrefix(rename[0], "/remote/docs/file.tmp-") || rename[1] != "/remote/docs/file" || (<-h.modes)&0o777 != 0o640 {
		t.Fatalf("unexpected temporary-file publication: %q", rename)
	}
	if exists, err := s.Exists(strings.TrimPrefix(rename[0], "/remote/")); exists || err != nil {
		t.Fatalf("temporary file remains after rename: exists=%v, error=%v", exists, err)
	}
	if err := s.MoveUploadedFile(t.Context(), []string{"docs", "file"}, []string{"docs", "moved"}); err != nil {
		t.Fatal(err)
	}
	if exists, err := s.Exists("docs", "file"); exists || err != nil {
		t.Fatalf("source remains after move: exists=%v, error=%v", exists, err)
	}
	r, err := s.client.Open("/remote/docs/moved")
	if err != nil {
		t.Fatal(err)
	}
	content, err := io.ReadAll(r)
	closeErr := r.Close()
	if err != nil || closeErr != nil || string(content) != "complete payload" {
		t.Fatalf("moved content=%q, read error=%v, close error=%v", content, err, closeErr)
	}
	if err := s.MoveUploadedFile(t.Context(), []string{"missing"}, []string{"destination"}); err == nil {
		t.Fatal("move of a missing source succeeded")
	}
}

func TestSftpWriteFailuresDoNotPublishTarget(t *testing.T) {
	for _, tc := range []struct {
		name   string
		h      *sftpHandlers
		closed int32
	}{
		{name: "open", h: &sftpHandlers{openErr: true}},
		{name: "write", h: &sftpHandlers{writeErr: true}, closed: 1},
		{name: "close", h: &sftpHandlers{closeErr: true}, closed: 1},
		{name: "rename", h: &sftpHandlers{renameErr: true}, closed: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newSftpFixture(t, tc.h)
			err := s.AtomicWriteFile(t.Context(), 0o600, []byte("payload"), "target")
			if !os.IsPermission(err) {
				t.Fatalf("error=%v, want permission denial", err)
			}
			if exists, err := s.Exists("target"); exists || err != nil {
				t.Fatalf("failed write published target: exists=%v, error=%v", exists, err)
			}
			if got := tc.h.closed.Load(); got != tc.closed {
				t.Fatalf("file closes=%d, want %d", got, tc.closed)
			}
			wantRenames := 0
			if tc.h.renameErr {
				wantRenames = 1
			}
			if len(tc.h.renames) != wantRenames {
				t.Fatal("failed write attempted publication before successful close")
			}
		})
	}
}

func TestSftpFolderAndStatErrors(t *testing.T) {
	s := newSftpFixture(t, &sftpHandlers{mkdirErr: true})
	if err := s.CreateFolder(t.Context(), "denied"); !os.IsPermission(err) {
		t.Fatalf("mkdir error=%v, want permission denial", err)
	}
	s = newSftpFixture(t, &sftpHandlers{statErr: true})
	if exists, err := s.Exists("denied"); exists || !os.IsPermission(err) {
		t.Fatalf("stat denied: exists=%v, error=%v", exists, err)
	}
}

type closingSSHConn struct {
	ssh.Conn
	closed bool
}

func (c *closingSSHConn) Close() error {
	c.closed = true
	return errors.New("fixture close error")
}

func TestSftpClose(t *testing.T) {
	(&SftpFs{}).Close()
	s := newSftpFixture(t, &sftpHandlers{})
	conn := &closingSSHConn{}
	s.sshConn = &ssh.Client{Conn: conn}
	s.Close()
	if !conn.closed {
		t.Fatal("SSH connection was not closed")
	}
	if _, err := s.client.Stat("/"); err == nil {
		t.Fatal("SFTP client remained usable after close")
	}
}
