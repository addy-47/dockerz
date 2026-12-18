package cache

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// assertFilesDirectlyIn fails if any file under root was created outside wantDir.
func assertFilesDirectlyIn(t *testing.T, root, wantDir string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if got := filepath.Dir(path); got != wantDir {
			t.Errorf("file %s created in %s, want %s", path, got, wantDir)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
}

func TestCacheKey(t *testing.T) {
	tests := []struct {
		name string
		want string
	}{
		{name: "api", want: "api"},
		{name: "services/api", want: "services_api"},
		{name: "../x", want: ".._x"},
		{name: `a\b`, want: "a_b"},
		{name: "with space", want: "with_space"},
		{name: "", want: "_"},
	}
	for _, tt := range tests {
		if got := cacheKey(tt.name); got != tt.want {
			t.Errorf("cacheKey(%q) = %q, want %q", tt.name, got, tt.want)
		}
	}
}

// cacheKey maps "a/b" and "a_b" to the same file. A Get for the other name
// must be a miss, not a hit on someone else's entry.
func TestCacheBackendsRejectKeyCollision(t *testing.T) {
	dir := t.TempDir()
	backends := map[string]interface {
		Set(*CacheEntry) error
		Get(string) (*CacheEntry, bool)
	}{
		"file":     &FileCache{cacheDir: dir, config: &CacheConfig{}},
		"registry": &RegistryCache{cacheDir: dir, config: &CacheConfig{}},
		"layer":    &LayerCache{cacheDir: dir, config: &CacheConfig{}},
	}

	for backend, m := range backends {
		if err := m.Set(&CacheEntry{ServiceName: "a/b", Timestamp: time.Now(), TTL: time.Hour}); err != nil {
			t.Fatalf("%s Set(a/b): %v", backend, err)
		}
		if got, ok := m.Get("a_b"); ok {
			t.Errorf("%s: Get(a_b) hit colliding entry %+v, want miss", backend, got)
		}
		if got, ok := m.Get("a/b"); !ok || got.ServiceName != "a/b" {
			t.Errorf("%s: Get(a/b) = %+v, %v; want the stored entry", backend, got, ok)
		}
	}
}

// SCENE:   a cache entry past its TTL is a miss, not a stale hit.
// SEAM:    FileCache.Set -> FileCache.Get (and the on-disk entry).
// ASSERTS: Get returns (nil,false) for an expired entry and the stale file is
// removed from disk.
// MUTANT:  remove the `time.Since(entry.Timestamp) > entry.TTL` check (or the
// Clear call) in FileCache.Get.
func TestFileCacheExpiredEntryMissesAndClears(t *testing.T) {
	dir := t.TempDir()
	f := &FileCache{cacheDir: dir, config: &CacheConfig{}}

	expired := &CacheEntry{
		ServiceName: "svc",
		ImageHash:   "hash",
		Timestamp:   time.Now().Add(-time.Hour),
		TTL:         time.Minute,
	}
	if err := f.Set(expired); err != nil {
		t.Fatalf("Set: %v", err)
	}
	cacheFile := filepath.Join(dir, cacheKey("svc")+".json")
	if _, err := os.Stat(cacheFile); err != nil {
		t.Fatalf("cache file not written: %v", err)
	}

	got, ok := f.Get("svc")
	if ok || got != nil {
		t.Fatalf("Get(expired) = %+v, %v; want miss", got, ok)
	}
	if _, err := os.Stat(cacheFile); !os.IsNotExist(err) {
		t.Fatalf("expired cache file still on disk (stat err = %v), want removed", err)
	}
}

// SCENE:   hostile service names must not escape the cache directory.
// SEAM:    each cache backend's Set -> files on disk under the cache root.
// ASSERTS: every created file sits directly in cacheDir (no subdir, no escape).
// MUTANT:  cacheKey returns serviceName unchanged (then "../x" writes outside).
func TestCacheBackendsStayInsideCacheDir(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "cache")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir cache: %v", err)
	}
	manager := map[string]interface {
		Set(*CacheEntry) error
		Get(string) (*CacheEntry, bool)
	}{
		"file":     &FileCache{cacheDir: dir, config: &CacheConfig{}},
		"registry": &RegistryCache{cacheDir: dir, config: &CacheConfig{}},
		"layer":    &LayerCache{cacheDir: dir, config: &CacheConfig{}},
	}

	for backend, m := range manager {
		for _, name := range []string{"../x", "services/api", ".."} {
			entry := &CacheEntry{ServiceName: name, Timestamp: time.Now(), TTL: time.Hour}
			if err := m.Set(entry); err != nil {
				t.Fatalf("%s Set(%q): %v", backend, name, err)
			}
			assertFilesDirectlyIn(t, root, dir)
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("%s ReadDir: %v", backend, err)
			}
			for _, e := range entries {
				if e.IsDir() {
					t.Errorf("%s: service name %q created directory %q", backend, name, e.Name())
				}
			}
			got, ok := m.Get(name)
			if !ok || got.ServiceName != name {
				t.Errorf("%s: Get(%q) = %+v, %v; want stored entry", backend, name, got, ok)
			}
		}
	}
}
