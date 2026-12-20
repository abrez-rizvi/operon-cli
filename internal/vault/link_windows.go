//go:build windows

package vault

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// IsDirLink reports whether p is an NTFS directory junction or symlink (reparse point).
func IsDirLink(p string) (bool, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return false, err
	}
	sys, ok := fi.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return fi.Mode()&os.ModeSymlink != 0, nil
	}
	return sys.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

// CreateDirLink creates an NTFS directory junction (requires no Admin or Developer Mode).
// Idempotent when linkPath already points to targetPath.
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
		return fmt.Errorf("junction target %s: %w", absTarget, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("junction target %s is not a directory", absTarget)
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
			return fmt.Errorf("%s already exists and is not a junction", absLink)
		}
		existing, err := filepath.EvalSymlinks(absLink)
		want, wantErr := filepath.EvalSymlinks(absTarget)
		if err == nil && wantErr == nil && strings.EqualFold(filepath.Clean(existing), filepath.Clean(want)) {
			return nil
		}
		return fmt.Errorf("%s already exists and points to %q (want %q)", absLink, existing, absTarget)
	} else if !os.IsNotExist(err) {
		return err
	}

	cmd := exec.Command("cmd", "/c", "mklink", "/J", absLink, absTarget)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("mklink /J %s -> %s failed: %v (%s)", absLink, absTarget, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// RemoveDirLink removes a directory junction without touching target files.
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
		return fmt.Errorf("refusing to remove %s: not a junction", linkPath)
	}
	return os.Remove(linkPath)
}
