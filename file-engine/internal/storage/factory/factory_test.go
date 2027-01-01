package factory

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	gs "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/gcs"
	ls "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/local"
	ss "github.com/agslima/file-server-management/file-engine/internal/adapters/storage/s3"
)

func TestNewFromConfigLocalSelection(t *testing.T) {
	for _, backend := range []string{"", " \t", "local", " LoCaL \n"} {
		t.Run(backend, func(t *testing.T) {
			base := t.TempDir()
			st, err := NewFromConfig(t.Context(), Config{Backend: backend, LocalBase: base})
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := st.(*ls.LocalStorage); !ok {
				t.Fatalf("adapter=%T, want local storage", st)
			}
			if err := st.CreateFolder(t.Context(), "/tenants/acme/docs"); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(filepath.Join(base, "tenants", "acme", "docs"))
			if err != nil {
				t.Fatal(err)
			}
			if !info.IsDir() {
				t.Fatal("configured local root was not used")
			}
		})
	}
}

func TestNewFromConfigS3Forwarding(t *testing.T) {
	t.Setenv("AWS_CONFIG_FILE", filepath.Join(t.TempDir(), "config"))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(t.TempDir(), "credentials"))
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_DEFAULT_PROFILE", "")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_RETRY_MODE", "standard")
	requests := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		requests <- struct{}{}
		if r.Method != http.MethodPut || r.URL.Path != "/factory-bucket/namespace/docs/file" {
			t.Errorf("unexpected S3 request: %s %s", r.Method, r.URL)
		}
		if auth := r.Header.Get("Authorization"); !strings.Contains(auth, "Credential=fixture-key/") || !strings.Contains(auth, "/eu-west-1/s3/aws4_request") {
			t.Errorf("configured credentials/region were not used: %q", auth)
		}
		if r.Header.Get("X-Amz-Security-Token") != "fixture-token" {
			t.Error("session token was not forwarded")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != "payload" {
			t.Errorf("body=%q, error=%v", body, err)
		}
	}))
	t.Cleanup(server.Close)
	st, err := NewFromConfig(t.Context(), Config{
		Backend: " S3 ", S3Bucket: "factory-bucket", S3Prefix: "/namespace/", S3Region: "eu-west-1",
		S3Endpoint: server.URL, S3AccessKeyID: "fixture-key", S3SecretAccessKey: "fixture-secret", S3SessionToken: "fixture-token",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.(*ss.S3Storage); !ok {
		t.Fatalf("adapter=%T, want S3 storage", st)
	}
	if err := st.AtomicWrite(t.Context(), "/docs/file", strings.NewReader("payload")); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 1 {
		t.Fatalf("S3 requests=%d, want 1", len(requests))
	}
}

func TestNewFromConfigGCSForwarding(t *testing.T) {
	requests := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- struct{}{}
		if r.Method != http.MethodGet || r.URL.Path != "/storage/v1/b/factory-bucket/o" || r.URL.Query().Get("prefix") != "namespace/docs/" {
			t.Errorf("unexpected GCS request: %s %s", r.Method, r.URL)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"items":[]}`)
	}))
	t.Cleanup(server.Close)
	t.Setenv("STORAGE_EMULATOR_HOST", server.URL)
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(t.TempDir(), "unused.json"))
	st, err := NewFromConfig(t.Context(), Config{Backend: " GcS ", GCSBucket: "factory-bucket", GCSPrefix: "/namespace/"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := st.(*gs.GCSStorage); !ok {
		t.Fatalf("adapter=%T, want GCS storage", st)
	}
	items, err := st.List(t.Context(), "/docs")
	if err != nil || len(items) != 0 {
		t.Fatalf("listing=%v, error=%v", items, err)
	}
	if len(requests) != 1 {
		t.Fatalf("GCS requests=%d, want 1", len(requests))
	}
}

func TestNewFromConfigErrors(t *testing.T) {
	for _, tc := range []struct {
		backend, message string
	}{
		{"s3", "S3 bucket required"},
		{"gcs", "GCS bucket required"},
		{" unsupported ", "unknown storage backend:  unsupported "},
	} {
		t.Run(tc.backend, func(t *testing.T) {
			_, err := NewFromConfig(t.Context(), Config{Backend: tc.backend})
			if err == nil || err.Error() != tc.message {
				t.Fatalf("error=%v, want %q", err, tc.message)
			}
		})
	}
}
