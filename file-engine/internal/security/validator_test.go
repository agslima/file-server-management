package security

import (
	"path"
	"strings"
	"testing"
)

func TestNormalizeTenantPath(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{name: "normalizes separators", in: `tenants\acme\docs\a.txt`, want: "/tenants/acme/docs/a.txt"},
		{name: "rejects traversal", in: "/tenants/acme/../etc/passwd", wantErr: true},
		{name: "rejects non-tenant prefix", in: "/projects/a", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NormalizeTenantPath(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got path %q", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("want %q got %q", tc.want, got)
			}
		})
	}
}

func FuzzNormalizeTenantPath(f *testing.F) {
	for _, seed := range []string{
		"tenants\\acme\\docs\\report.txt",
		"/tenants/acme/docs/report.txt",
		"/tenants/acme/../other",
		"/projects/acme/docs",
		"/tenants//acme/docs",
		"/tenants/acme/a..b/report.txt",
		"/tenants/acme/%2e%2e/other",
		"/tenants/acme/./docs",
		"/tenants/acme/目录/报告.txt",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		got, err := NormalizeTenantPath(raw)
		if err != nil {
			return
		}
		validateFuzzNormalizedTenantPath(t, got)

		again, err := NormalizeTenantPath(got)
		if err != nil {
			t.Fatalf("normalizing an accepted canonical path failed: %v", err)
		}
		if again != got {
			t.Fatalf("normalization is not idempotent: first %q, second %q", got, again)
		}
	})
}

// validateFuzzNormalizedTenantPath asserts the invariants every
// error-free NormalizeTenantPath result must satisfy.
func validateFuzzNormalizedTenantPath(t *testing.T, got string) {
	t.Helper()
	if !strings.HasPrefix(got, "/tenants/") {
		t.Fatalf("successful normalization escaped tenant prefix: %q", got)
	}
	if got != path.Clean(got) {
		t.Fatalf("normalized tenant path is not clean: %q", got)
	}
	if strings.Contains(got, "\\") || strings.Contains(got, "//") {
		t.Fatalf("normalized tenant path contains a non-canonical separator: %q", got)
	}
	parts := strings.Split(strings.TrimPrefix(got, "/"), "/")
	if len(parts) < 3 || parts[1] == "" {
		t.Fatalf("successful normalization returned an incomplete tenant path: %q", got)
	}
	for _, segment := range parts {
		if segment == ".." {
			t.Fatalf("successful normalization retained traversal segment: %q", got)
		}
	}
}
