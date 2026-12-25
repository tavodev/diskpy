//go:build darwin

package fsevents

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tavodev/diskpy/internal/scan"
)

func TestSince(t *testing.T) {
	if testing.Short() {
		t.Skip("requires the macOS FSEvents journal")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "sub")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second) // let fseventsd flush the setup events

	id := Now()
	if err := os.WriteFile(filepath.Join(sub, "f"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	var changes []scan.Change
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		changes, err = Since(root, id, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(changes, func(c scan.Change) bool {
			return c.Path == sub || c.Path == filepath.Join(sub, "f") && c.File
		}) {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Errorf("change in %s not reported; got %+v", sub, changes)
}

func TestSinceNothing(t *testing.T) {
	if testing.Short() {
		t.Skip("requires the macOS FSEvents journal")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	changes, err := Since(root, Now(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 0 {
		t.Errorf("expected no changes, got %+v", changes)
	}
}

func TestSinceFileModification(t *testing.T) {
	if testing.Short() {
		t.Skip("requires the macOS FSEvents journal")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "existing")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	id := Now()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("more")
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		changes, err := Since(root, id, 5*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(changes, scan.Change{Path: path, File: true}) {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Errorf("an in-place write to %s was not reported as a file modification", path)
}
