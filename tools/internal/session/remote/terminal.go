package remote

import (
	"fmt"
	"os/signal"
	"syscall"

	"golang.org/x/sys/unix"
)

// muteInput takes the terminal back from SSH's foreground process group.
// Restoring the terminal discards offline typing. Once SSH takes over,
// typeahead works normally, even if the remote program is slow to redraw.
func muteInput() (func() error, error) {
	signal.Ignore(syscall.SIGTTOU)
	defer signal.Reset(syscall.SIGTTOU)

	if err := unix.IoctlSetPointerInt(0, unix.TIOCSPGRP, unix.Getpgrp()); err != nil {
		return nil, fmt.Errorf("reclaim pane terminal: %w", err)
	}

	original, err := unix.IoctlGetTermios(0, readAttrs)
	if err != nil {
		return nil, fmt.Errorf("read pane terminal settings: %w", err)
	}

	quiet := *original
	quiet.Iflag &^= unix.IXON
	quiet.Lflag &^= unix.ECHO | unix.ECHONL | unix.ISIG

	if err := unix.IoctlSetTermios(0, flushAttrs, &quiet); err != nil {
		return nil, fmt.Errorf("mute pane input: %w", err)
	}

	return func() error {
		if err := unix.IoctlSetTermios(0, flushAttrs, original); err != nil {
			return fmt.Errorf("restore pane input: %w", err)
		}

		return nil
	}, nil
}
