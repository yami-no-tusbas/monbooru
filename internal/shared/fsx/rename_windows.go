package fsx

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// OpenReplaceable opens a preview without holding up a replacement on Windows.
func OpenReplaceable(path string) (*os.File, error) {
	name, err := windowsPath(path)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	return os.NewFile(uintptr(h), path), nil
}

func windowsPath(path string) (*uint16, error) {
	abs, err := absoluteWindowsPath(path)
	if err != nil {
		return nil, err
	}
	return windows.UTF16PtrFromString(abs)
}

func absoluteWindowsPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if len(abs) >= 248 && !strings.HasPrefix(abs, `\\?\`) {
		if tail, ok := strings.CutPrefix(abs, `\\`); ok {
			abs = `\\?\UNC\` + tail
		} else {
			abs = `\\?\` + abs
		}
	}
	return abs, nil
}

// Replace installs a complete file. When a reader holds the destination,
// the POSIX flag leaves it on the old file while new opens get the replacement.
func Replace(staged, path string) error {
	err := os.Rename(staged, path)
	if !renameMayBeBlocked(err) {
		return err
	}
	if _, statErr := os.Lstat(path); statErr == nil {
		if err := replaceOpenFile(staged, path); err == nil {
			return nil
		}
	}
	// Older Windows and some filesystems do not implement this information class.
	return rename(staged, path)
}

func replaceOpenFile(staged, path string) error {
	src, err := windowsPath(staged)
	if err != nil {
		return err
	}
	dst, err := absoluteWindowsPath(path)
	if err != nil {
		return err
	}
	name, err := windows.UTF16FromString(dst)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(src, windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)

	// FILE_RENAME_INFO is followed by the UTF-16 name without its terminator.
	type renameInfo struct {
		Flags     uint32
		Root      windows.Handle
		NameBytes uint32
		Name      uint16
	}
	var info renameInfo
	n := len(name) - 1
	buf := make([]byte, int(unsafe.Offsetof(info.Name))+n*2)
	p := (*renameInfo)(unsafe.Pointer(&buf[0]))
	p.Flags = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS
	p.NameBytes = uint32(n * 2)
	copy(unsafe.Slice(&p.Name, n), name[:n])
	return windows.SetFileInformationByHandle(h, windows.FileRenameInfoEx, &buf[0], uint32(len(buf)))
}

const (
	renameRetryFor  = time.Second
	renameRetryStep = 50 * time.Millisecond
)

func renameMayBeBlocked(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}

// An antivirus scanner or an indexer holding the target for a moment fails the rename.
func rename(oldpath, newpath string) error {
	deadline := time.Now().Add(renameRetryFor)
	for {
		err := os.Rename(oldpath, newpath)
		if !renameMayBeBlocked(err) {
			return err
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(renameRetryStep)
	}
}
