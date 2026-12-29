package local

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/agslima/file-server-management/file-engine/internal/storage"
)

func TestStageReservationAcrossReplicas(t *testing.T) {
	root := t.TempDir()
	a, b := New(root), New(root)
	limits := storage.StageLimits{TenantBytes: 4, VolumeBytes: 6, TenantCount: 3, VolumeCount: 4}
	a.ConfigureStageLimits(limits)
	b.ConfigureStageLimits(limits)
	r, w := io.Pipe()
	defer func() { _ = w.Close() }()
	done := make(chan error, 1)
	go func() { done <- a.AtomicWrite(t.Context(), "/quarantine/acme/a", r) }()
	if _, err := w.Write([]byte("1234")); err != nil {
		t.Fatal(err)
	}
	// The second read starts only once the first block has been written.
	if _, err := w.Write(nil); err != nil {
		t.Fatal(err)
	}
	u, err := b.StageUsage(t.Context(), "acme")
	if err != nil || u.Reservations != 1 || u.ReservedBytes != 4 {
		t.Fatal(u, err)
	}
	if err := b.AtomicWrite(t.Context(), "/quarantine/acme/b", strings.NewReader("b")); !errors.Is(err, storage.ErrStageCapacity) {
		t.Fatal(err)
	}
	if err := b.AtomicWrite(t.Context(), "/quarantine/beta/b", strings.NewReader("bb")); err != nil {
		t.Fatal(err)
	}
	if err := w.CloseWithError(io.ErrUnexpectedEOF); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	u, err = b.StageUsage(t.Context(), "acme")
	if err != nil || u.TenantCount != 0 || u.VolumeBytes != 2 {
		t.Fatal(u, err)
	}
}

func TestStageReservationGrowth(t *testing.T) {
	root := t.TempDir()
	st := New(root)
	limits := storage.DefaultStageLimits()
	limits.TenantBytes = (1 << 20) + 1
	st.ConfigureStageLimits(limits)
	const path = "/quarantine/acme/large"
	data := strings.Repeat("a", int(limits.TenantBytes))
	if err := st.AtomicWrite(t.Context(), path, strings.NewReader(data+"b")); !errors.Is(err, storage.ErrStageCapacity) {
		t.Fatal(err)
	}
	if ok, err := st.Exists(t.Context(), path); err != nil || ok {
		t.Fatal(ok, err)
	}
	if err := st.AtomicWrite(t.Context(), path, strings.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	usage, err := st.StageUsage(t.Context(), "acme")
	if err != nil || usage.TenantBytes != limits.TenantBytes || usage.Reservations != 0 {
		t.Fatal(usage, err)
	}
}
