package storage

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDirectoryWriterLockAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	first, err := LockDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := LockDirectory(dir); err == nil {
		second.Close()
		t.Fatal("second writer acquired lock")
	}
	if err = first.Close(); err != nil {
		t.Fatal(err)
	}
	next, err := LockDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = next.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(dir, ".writer.lock")); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "unrelated")
	if err = os.WriteFile(target, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(target, filepath.Join(dir, ".writer.lock")); err != nil {
		t.Fatal(err)
	}
	if lock, err := LockDirectory(dir); err == nil {
		lock.Close()
		t.Fatal("lock followed symlink")
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "keep" {
		t.Fatal("lock modified unrelated target")
	}
	linked := filepath.Join(t.TempDir(), "staging")
	if err = os.Symlink(t.TempDir(), linked); err != nil {
		t.Fatal(err)
	}
	if lock, err := LockDirectory(linked); err == nil {
		lock.Close()
		t.Fatal("staging symlink accepted")
	}
}
