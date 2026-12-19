//go:build unix

package httpapi

import (
	"os"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func openOutputDirectory(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_CLOEXEC|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

// Resolve every component relative to an already-open directory. A rename
// or symlink swap must not turn validation into a different file open.
func openOutputAt(root *os.File, path string) *os.File {
	parent := int(root.Fd())
	const flags = unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC | unix.O_NOCTTY
	for {
		name, rest, more := strings.Cut(path, "/")
		if !more {
			var st unix.Stat_t
			if unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 {
				return nil
			}
			fd, err := unix.Openat(parent, name, flags, 0)
			if err != nil {
				return nil
			}
			f := os.NewFile(uintptr(fd), name)
			info, err := f.Stat()
			if err != nil || !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
				f.Close()
				return nil
			}
			return f
		}
		next, err := unix.Openat(parent, name, flags|unix.O_DIRECTORY, 0)
		if err != nil {
			return nil
		}
		defer unix.Close(next)
		parent, path = next, rest
	}
}
