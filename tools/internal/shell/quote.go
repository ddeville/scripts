// Package shell builds commands for POSIX and fish login shells.
package shell

import "strings"

// Escape backslashes outside the single quotes so fish preserves them too.
var escape = strings.NewReplacer("'", "'\\''", "\\", "'\\\\'")

// Join renders literal arguments as a single shell command line.
func Join(args ...string) string {
	var line strings.Builder

	for i, arg := range args {
		if i > 0 {
			line.WriteByte(' ')
		}

		line.WriteByte('\'')
		line.WriteString(escape.Replace(arg))
		line.WriteByte('\'')
	}

	return line.String()
}
