package contract_test

import (
	"testing"

	"github.com/agslima/file-server-management/file-engine/internal/adapters/storage/contract"
	"github.com/agslima/file-server-management/file-engine/internal/storage"
	"github.com/agslima/file-server-management/file-engine/internal/storage/factory"
)

// Exercise the default configuration through the same factory as File Engine.
// Each parallel contract case needs its own isolated volume.
func TestDefaultStorageContract(t *testing.T) {
	contract.RunStorageContractSuite(t, func(t *testing.T) storage.Storage {
		t.Helper()
		st, err := factory.NewFromConfig(t.Context(), factory.Config{LocalBase: t.TempDir()})
		if err != nil {
			t.Fatalf("default storage: %v", err)
		}
		return st
	})
}
