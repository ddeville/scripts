package remote

import "golang.org/x/sys/unix"

const (
	readAttrs  = unix.TCGETS
	flushAttrs = unix.TCSETSF
)
