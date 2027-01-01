package agents

import (
	"path/filepath"
	"strings"
)

// InDirectory selects conversations in a checkout or one of its subdirectories.
func InDirectory(items []Agent, host, directory string) []Agent {
	if directory == "" {
		return nil
	}

	directory = canonicalDirectory(host, directory)

	var matches []Agent

	for _, item := range items {
		if item.Host != host || item.Cwd == "" {
			continue
		}

		relative, err := filepath.Rel(directory, canonicalDirectory(host, item.Cwd))
		if err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
			matches = append(matches, item)
		}
	}

	return matches
}

func canonicalDirectory(host, path string) string {
	if host != "" {
		return filepath.Clean(path)
	}

	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}

	return filepath.Clean(path)
}
