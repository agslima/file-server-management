package fsadapter

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSafeJoinNormalizesPaths(t *testing.T) {
	base := t.TempDir()
	for _, tc := range []struct {
		name  string
		parts []string
		want  string
	}{
		{"no parts", nil, base},
		{"empty part", []string{""}, base},
		{"nested", []string{"docs", "nested", "file.txt"}, filepath.Join(base, "docs", "nested", "file.txt")},
		{"dot segments", []string{"docs", ".", "nested", "..", "file.txt"}, filepath.Join(base, "docs", "file.txt")},
		{"root-relative input", []string{string(filepath.Separator) + "docs", "file.txt"}, filepath.Join(base, "docs", "file.txt")},
		{"dots in filename", []string{"docs", "report..txt"}, filepath.Join(base, "docs", "report..txt")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := SafeJoin(base, tc.parts...)
			if err != nil || got != tc.want {
				t.Fatalf("SafeJoin(%q, %q)=%q, %v; want %q", base, tc.parts, got, err, tc.want)
			}
		})
	}
	if got, err := SafeJoin(filepath.Join("relative", "root"), "docs", "file"); err != nil || got != filepath.Join("relative", "root", "docs", "file") {
		t.Fatalf("relative base: path=%q, error=%v", got, err)
	}
	entries, err := os.ReadDir(base)
	if err != nil || len(entries) != 0 {
		t.Fatalf("joining paths modified filesystem: %v, %v", entries, err)
	}
}

func TestSafeJoinRejectsTraversal(t *testing.T) {
	base := filepath.Join(t.TempDir(), "base")
	for _, parts := range [][]string{
		{"..", "escape"},
		{"docs", "..", "..", "escape"},
		{"..", "base-sibling", "file"},
		{".."},
	} {
		got, err := SafeJoin(base, parts...)
		if got != "" || err == nil || err.Error() != "outside base" {
			t.Errorf("SafeJoin(%q, %q)=%q, %v; want empty path and traversal error", base, parts, got, err)
		}
	}
}
