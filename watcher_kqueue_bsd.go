//go:build dragonfly || freebsd || netbsd || openbsd

package fswatch

import (
	"os"

	"golang.org/x/sys/unix"
)

const openFlags = os.O_RDONLY | unix.O_NONBLOCK
