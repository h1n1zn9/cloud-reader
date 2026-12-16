package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsolatedCache(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("DATA_DIR", "isolated")
	t.Setenv("CACHE_DIR", "")
	if err := os.Unsetenv("CACHE_DIR"); err != nil {
		t.Fatal(err)
	}
	if got := Load().CacheDir; got != filepath.Join("isolated", "cache") {
		t.Fatal(got)
	}
}
