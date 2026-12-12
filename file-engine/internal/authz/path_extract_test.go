package authz

import (
	"path"
	"strings"
	"testing"

	pb "github.com/agslima/file-server-management/file-engine/pkg/generated"
)

func TestExtractPathNormalizesCreateFolder(t *testing.T) {
	p, err := ExtractPath(&pb.CreateFolderRequest{ParentPath: "tenants/acme/projects//", FolderName: "reports"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p != "/tenants/acme/projects/reports" {
		t.Fatalf("unexpected path: %s", p)
	}
}

func TestExtractPathRejectsTraversal(t *testing.T) {
	_, err := ExtractPath(&pb.CreateFolderRequest{ParentPath: "/tenants/acme/projects", FolderName: "../escape"})
	if err == nil {
		t.Fatalf("expected traversal error")
	}
}

func TestNormalizePathHandlesWindowsAndWhitespace(t *testing.T) {
	p, err := NormalizePath(`  \\tenants\\acme\\projects\\q1  `)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p != "/tenants/acme/projects/q1" {
		t.Fatalf("unexpected normalized path: %s", p)
	}
}

func TestNormalizePathAllowsDotContainingNames(t *testing.T) {
	p, err := NormalizePath("/tenants/acme/a..b/report.txt")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p != "/tenants/acme/a..b/report.txt" {
		t.Fatalf("unexpected normalized path: %s", p)
	}
}

func TestTenantFromPath(t *testing.T) {
	tenant, err := TenantFromPath("/tenants/acme/projects/reports")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if tenant != "acme" {
		t.Fatalf("expected tenant acme, got %s", tenant)
	}
}

func TestTenantFromPathRejectsNonTenantRoot(t *testing.T) {
	_, err := TenantFromPath("/public/shared")
	if err == nil {
		t.Fatalf("expected tenant scope error")
	}
}

func FuzzNormalizePath(f *testing.F) {
	for _, seed := range []string{
		"",
		"/",
		"tenants/acme/docs/report.txt",
		"\\\\tenants\\\\acme\\\\docs\\\\report.txt",
		"/tenants/acme/../other",
		"/tenants/acme/a..b/report.txt",
		"//tenants///acme//docs",
		"/tenants/acme/%2e%2e/other",
		"/tenants/acme/./docs",
		"/tenants/acme/../../etc/passwd",
		"/tenants/acme/目录/报告.txt",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		got, err := NormalizePath(raw)
		if err != nil {
			return
		}
		if !strings.HasPrefix(got, "/") {
			t.Fatalf("successful normalization must be absolute: %q", got)
		}
		if got != path.Clean(got) {
			t.Fatalf("normalized path is not clean: %q", got)
		}
		if strings.Contains(got, "\\") || strings.Contains(got, "//") {
			t.Fatalf("normalized path contains a non-canonical separator: %q", got)
		}
		for _, segment := range strings.Split(got, "/") {
			if segment == ".." {
				t.Fatalf("successful normalization retained traversal segment: %q", got)
			}
		}

		again, err := NormalizePath(got)
		if err != nil {
			t.Fatalf("normalizing an accepted canonical path failed: %v", err)
		}
		if again != got {
			t.Fatalf("normalization is not idempotent: first %q, second %q", got, again)
		}
	})
}

func FuzzTenantFromPath(f *testing.F) {
	for _, seed := range []string{
		"/tenants/acme",
		"/tenants/acme/projects/reports",
		"tenants/acme/docs",
		"/tenants//acme/docs",
		"/public/shared",
		"/tenants/acme/../other",
		"/tenants/./docs",
		"/tenants/acme/%2e%2e/other",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, raw string) {
		tenant, err := TenantFromPath(raw)
		if err != nil {
			return
		}
		if tenant == "" {
			t.Fatal("successful tenant resolution returned an empty tenant")
		}
		normalized, err := NormalizePath(raw)
		if err != nil {
			t.Fatalf("tenant path was accepted but normalization failed: %v", err)
		}
		parts := strings.Split(strings.TrimPrefix(normalized, "/"), "/")
		if len(parts) < 2 || parts[0] != "tenants" || parts[1] != tenant {
			t.Fatalf("tenant %q does not match normalized path %q", tenant, normalized)
		}
	})
})
