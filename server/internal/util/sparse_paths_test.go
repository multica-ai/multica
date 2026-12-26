package util

import (
	"errors"
	"slices"
	"testing"
)

func TestNormalizeSparsePaths(t *testing.T) {
	t.Parallel()

	t.Run("empty returns nil", func(t *testing.T) {
		got, err := NormalizeSparsePaths(nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if got != nil {
			t.Fatalf("got %v, want nil", got)
		}
	})

	t.Run("normalizes slashes trims and dedupes", func(t *testing.T) {
		got, err := NormalizeSparsePaths([]string{
			" services/api/ ",
			`packages\shared\`,
			"services/api",
			"apps/web",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := []string{"services/api", "packages/shared", "apps/web"}
		if !slices.Equal(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	})

	invalid := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"whitespace", "   "},
		{"root slash", "/"},
		{"unix absolute", "/etc/passwd"},
		{"windows backslash absolute", `\Windows\System32`},
		{"windows drive", `C:\repo\pkg`},
		{"windows drive relative", "C:pkg"},
		{"dot", "."},
		{"dot prefix", "./services/api"},
		{"dotdot", ".."},
		{"parent escape", "../outside"},
		{"nested traversal", "services/../other"},
		{"empty segment", "services//api"},
		{"git dir", ".git"},
		{"git subpath", ".git/hooks"},
		{"nested git", "packages/.git/config"},
		{"nul byte", "services/\x00api"},
		{"newline", "services/api\npackages/web"},
		{"carriage return", "services/api\r"},
	}

	for _, tc := range invalid {
		t.Run("rejects "+tc.name, func(t *testing.T) {
			_, err := NormalizeSparsePaths([]string{tc.raw})
			if !errors.Is(err, ErrInvalidSparsePath) {
				t.Fatalf("NormalizeSparsePaths(%q) err = %v, want ErrInvalidSparsePath", tc.raw, err)
			}
		})
	}
}

func TestSparsePathsEqual(t *testing.T) {
	t.Parallel()

	if !SparsePathsEqual(nil, []string{}) {
		t.Fatal("empty slices should be equal")
	}
	if !SparsePathsEqual([]string{"apps/web", "services/api/"}, []string{"services/api", "apps/web"}) {
		t.Fatal("same set in different order should be equal")
	}
	if SparsePathsEqual([]string{"apps/web"}, []string{"apps/web", "services/api"}) {
		t.Fatal("different sets should not be equal")
	}
}
