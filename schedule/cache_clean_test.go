package schedule

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRemoveStaleVipsTemps(t *testing.T) {
	tempDir := t.TempDir()
	olderThan := time.Now().Add(-10 * time.Minute)
	staleTime := olderThan.Add(-time.Minute)
	freshTime := time.Now()

	staleFile := filepath.Join(tempDir, "vips-100-2952712021.v")
	staleDir := filepath.Join(tempDir, "vips-stale-dir")
	freshFile := filepath.Join(tempDir, "vips-fresh.v")
	unrelated := filepath.Join(tempDir, "other-cache.v")

	if err := os.WriteFile(staleFile, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(staleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staleDir, "nested.v"), []byte("nested"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(freshFile, []byte("fresh"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unrelated, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{staleFile, staleDir, unrelated} {
		if err := os.Chtimes(path, staleTime, staleTime); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chtimes(freshFile, freshTime, freshTime); err != nil {
		t.Fatal(err)
	}

	removeStaleVipsTemps(tempDir, olderThan)

	if _, err := os.Stat(staleFile); !os.IsNotExist(err) {
		t.Fatalf("expected stale vips file to be removed, stat error: %v", err)
	}
	if _, err := os.Stat(staleDir); !os.IsNotExist(err) {
		t.Fatalf("expected stale vips directory to be removed, stat error: %v", err)
	}
	if _, err := os.Stat(freshFile); err != nil {
		t.Fatalf("expected fresh vips file to be kept: %v", err)
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatalf("expected unrelated file to be kept: %v", err)
	}
}

func TestRemoveStaleVipsTempsMissingDir(t *testing.T) {
	removeStaleVipsTemps(filepath.Join(t.TempDir(), "missing"), time.Now())
}
