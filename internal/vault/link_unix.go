//go:build !windows

package vault

import (
	"fmt"
	"os"
	"path/filepath"
)

// IsDirLink reports whether p is a symlink.
func IsDirLink(p string) (bool, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return false, err
	}
	return fi.Mode()&os.ModeSymlink != 0, nil
}

// CreateDirLink creates a directory symlink. Idempotent when linkPath already points to targetPath.
func CreateDirLink(linkPath, targetPath string) error {
	absLink, err := filepath.Abs(linkPath)
	if err != nil {
		return err
	}
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return err
	}

	fi, err := os.Stat(absTarget)
	if err != nil {
		return fmt.Errorf("symlink target %s: %w", absTarget, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("symlink target %s is not a directory", absTarget)
	}

	if err := os.MkdirAll(filepath.Dir(absLink), 0o755); err != nil {
		return err
	}

	if _, err := os.Lstat(absLink); err == nil {
		isLink, err := IsDirLink(absLink)
		if err != nil {
			return err
		}
		if !isLink {
			return fmt.Errorf("%s already exists and is not a symlink", absLink)
		}
		existing, err := filepath.EvalSymlinks(absLink)
		want, wantErr := filepath.EvalSymlinks(absTarget)
		if err == nil && wantErr == nil && filepath.Clean(existing) == filepath.Clean(want) {
			return nil
		}
		return fmt.Errorf("%s already exists and points to %q (want %q)", absLink, existing, absTarget)
	} else if !os.IsNotExist(err) {
		return err
	}

	return os.Symlink(absTarget, absLink)
}

// RemoveDirLink removes a directory symlink without touching target files.
// Refuses to remove a real directory.
func RemoveDirLink(linkPath string) error {
	_, err := os.Lstat(linkPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	isLink, err := IsDirLink(linkPath)
	if err != nil {
		return err
	}
	if !isLink {
		return fmt.Errorf("refusing to remove %s: not a symlink", linkPath)
	}
	return os.Remove(linkPath)
}
