package storage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// LockDirectory establishes nonblocking ownership of a single-writer staging
// namespace. The directory and lock file cannot be symlinks.
func LockDirectory(directory string) (*os.File, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, fmt.Errorf("create writer directory: %w", err)
	}
	info, err := os.Lstat(directory)
	if err != nil {
		return nil, fmt.Errorf("inspect writer directory: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("writer path must be a directory")
	}
	fd, err := unix.Open(filepath.Join(directory, ".writer.lock"), unix.O_CREAT|unix.O_RDWR|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, fmt.Errorf("open writer lock: %w", err)
	}
	file := os.NewFile(uintptr(fd), "writer lock")
	var stat unix.Stat_t
	if err = unix.Fstat(fd, &stat); err != nil {
		return nil, errors.Join(fmt.Errorf("stat writer lock: %w", err), file.Close())
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFREG {
		return nil, errors.Join(fmt.Errorf("writer lock must be a regular file"), file.Close())
	}
	if err = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return nil, errors.Join(fmt.Errorf("storage already has a writer: %w", err), file.Close())
	}
	return file, nil
}
