package remote

import "golang.org/x/sys/unix"

const (
	readAttrs  = unix.TIOCGETA
	flushAttrs = unix.TIOCSETAF
)
