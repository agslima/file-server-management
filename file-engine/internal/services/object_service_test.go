package services

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

type objectStorageProbe struct {
	storage.Storage
	list  func(context.Context, string) ([]storage.ObjectInfo, error)
	open  func(context.Context, string) (io.ReadCloser, error)
	write func(context.Context, string, io.Reader) error
}

func (s objectStorageProbe) List(ctx context.Context, prefix string) ([]storage.ObjectInfo, error) {
	return s.list(ctx, prefix)
}

func (s objectStorageProbe) Open(ctx context.Context, path string) (io.ReadCloser, error) {
	return s.open(ctx, path)
}

func (s objectStorageProbe) AtomicWrite(ctx context.Context, path string, r io.Reader) error {
	return s.write(ctx, path, r)
}

func TestObjectServiceDelegatesReads(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	denied := errors.New("storage access denied")
	for _, storageErr := range []error{nil, denied} {
		items := []storage.ObjectInfo{{Path: "/docs/file", Size: 7, Owner: "alice", Checksum: "abc", ModifiedAt: time.Unix(123, 0)}}
		reader := io.NopCloser(strings.NewReader("payload"))
		if storageErr != nil {
			items, reader = nil, nil
		}
		listCalls, openCalls := 0, 0
		service := NewObjectService(objectStorageProbe{
			list: func(gotCtx context.Context, prefix string) ([]storage.ObjectInfo, error) {
				listCalls++
				if gotCtx != ctx || prefix != "/docs" {
					t.Errorf("List arguments changed: context=%v, prefix=%q", gotCtx, prefix)
				}
				return items, storageErr
			},
			open: func(gotCtx context.Context, path string) (io.ReadCloser, error) {
				openCalls++
				if gotCtx != ctx || path != "/docs/file" {
					t.Errorf("Open arguments changed: context=%v, path=%q", gotCtx, path)
				}
				return reader, storageErr
			},
		})
		got, err := service.List(ctx, "/docs")
		if !errors.Is(err, storageErr) || !reflect.DeepEqual(got, items) || listCalls != 1 {
			t.Fatalf("List=%v, error=%v, calls=%d", got, err, listCalls)
		}
		opened, err := service.Open(ctx, "/docs/file")
		if !errors.Is(err, storageErr) || opened != reader || openCalls != 1 {
			t.Fatalf("Open=%v, error=%v, calls=%d", opened, err, openCalls)
		}
		if opened != nil {
			body, err := io.ReadAll(opened)
			if err != nil || string(body) != "payload" {
				t.Fatalf("opened content=%q, error=%v", body, err)
			}
			if err := opened.Close(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestObjectServiceUploadChecksumsAndFailures(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var writeErr error
	var writtenPath, writtenBody string
	service := NewObjectService(objectStorageProbe{write: func(gotCtx context.Context, path string, r io.Reader) error {
		if gotCtx != ctx {
			t.Error("upload context was not forwarded")
		}
		body, err := io.ReadAll(r)
		if err != nil {
			t.Fatal(err)
		}
		writtenPath, writtenBody = path, string(body)
		return writeErr
	}})
	if got, ok := service.Checksum("/docs/file"); ok || got != "" {
		t.Fatalf("checksum exists before upload: %q, %v", got, ok)
	}
	for _, tc := range []struct{ content, checksum string }{
		{"abc", "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"},
		{"", "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
	} {
		if err := service.Upload(ctx, "/docs/file", []byte(tc.content)); err != nil {
			t.Fatal(err)
		}
		if writtenPath != "/docs/file" || writtenBody != tc.content {
			t.Fatalf("write path=%q, body=%q", writtenPath, writtenBody)
		}
		if got, ok := service.Checksum("/docs/file"); !ok || got != tc.checksum {
			t.Fatalf("checksum=%q, found=%v; want %q", got, ok, tc.checksum)
		}
		writeErr = errors.New("atomic write failed")
		if err := service.Upload(ctx, "/docs/file", []byte("failed replacement")); !errors.Is(err, writeErr) {
			t.Fatalf("upload error=%v, want storage error", err)
		}
		if got, ok := service.Checksum("/docs/file"); !ok || got != tc.checksum {
			t.Fatalf("failed replacement changed checksum: %q, %v", got, ok)
		}
		if err := service.Upload(ctx, "/new", []byte("failed upload")); !errors.Is(err, writeErr) {
			t.Fatalf("new upload error=%v, want storage error", err)
		}
		if got, ok := service.Checksum("/new"); ok || got != "" {
			t.Fatalf("failed upload created checksum: %q, %v", got, ok)
		}
		writeErr = nil
	}
}

func TestObjectServiceConcurrentChecksumAccess(t *testing.T) {
	service := NewObjectService(objectStorageProbe{write: func(_ context.Context, _ string, r io.Reader) error {
		_, err := io.Copy(io.Discard, r)
		return err
	}})
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			for range 20 {
				if err := service.Upload(t.Context(), "/shared", []byte("abc")); err != nil {
					t.Error(err)
					return
				}
				if got, ok := service.Checksum("/shared"); !ok || got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
					t.Errorf("concurrent checksum=%q, found=%v", got, ok)
				}
			}
		})
	}
	workers.Wait()
}
