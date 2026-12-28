// Package staging supplies a synchronous fault fixture for upload tests.
package staging

import (
	"context"
	"errors"
	"io"
	"strings"

	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

// FailedDelete fails only retirement after a successful destination write.
type FailedDelete struct {
	storage.Storage
	Publications int
	Retirements  int
}

func (s *FailedDelete) AtomicWrite(ctx context.Context, path string, r io.Reader) error {
	err := s.Storage.AtomicWrite(ctx, path, r)
	if err == nil && strings.HasPrefix(path, "/tenants/") {
		s.Publications++
	}
	return err
}

func (s *FailedDelete) Delete(ctx context.Context, path string) error {
	if s.Publications > 0 && strings.HasPrefix(path, "/quarantine/") {
		s.Retirements++
		return errors.New("injected stage deletion failure")
	}
	return s.Storage.Delete(ctx, path)
}
