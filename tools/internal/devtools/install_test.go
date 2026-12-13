//nolint:testpackage // Exercise the private installer paths and HTTP client without touching the user's home.
package devtools

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type jqRelease struct {
	version, executable string
	corrupt             bool
	requests            int
}

func (j *jqRelease) RoundTrip(req *http.Request) (*http.Response, error) {
	j.requests++

	var body string

	switch req.URL.String() {
	case "https://api.github.com/repos/jqlang/jq/releases/latest":
		body = fmt.Sprintf(`{"tag_name":"jq-%s","assets":[{"name":"jq-linux-amd64","digest":"sha256:%x"}]}`,
			j.version, sha256.Sum256([]byte(j.executable)))
	case "https://github.com/jqlang/jq/releases/download/jq-" + j.version + "/jq-linux-amd64":
		body = j.executable
		if j.corrupt {
			body += "corrupt"
		}
	default:
		return nil, fmt.Errorf("%w: unexpected request to %s", os.ErrInvalid, req.URL)
	}

	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func setup(t *testing.T) (*Installer, Tool, *jqRelease) {
	t.Helper()

	upstream := &jqRelease{version: "1.0", executable: "#!/bin/sh\necho jq-1.0\n"}
	i := &Installer{
		bin: t.TempDir(), tools: t.TempDir(), cache: t.TempDir(),
		client: &http.Client{Transport: upstream},
	}

	return i, catalogTool(t, "amd64", "jq"), upstream
}

func TestInstallAndOfflineRepair(t *testing.T) {
	t.Parallel()
	i, tool, upstream := setup(t)

	if _, err := i.Run(t.Context(), tool, Options{Check: true}); !errors.Is(err, errMissing) {
		t.Fatalf("check missing tool: %v", err)
	}

	if _, err := i.Run(t.Context(), tool, Options{}); err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(i.bin, tool.Name)

	before, err := os.Readlink(link)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := i.Run(t.Context(), tool, Options{}); err != nil {
		t.Fatal(err)
	}

	if after, err := os.Readlink(link); err != nil || after != before {
		t.Fatalf("reinstalled healthy tool: %q, %v", after, err)
	}

	if err := os.Remove(before); err != nil {
		t.Fatal(err)
	}

	if _, err := i.Run(t.Context(), tool, Options{Check: true}); err == nil {
		t.Fatal("check accepted a broken symlink")
	}

	if _, err := i.Run(t.Context(), tool, Options{Offline: true}); err != nil {
		t.Fatal(err)
	}

	if _, err := i.Run(t.Context(), tool, Options{Check: true}); err != nil {
		t.Fatal(err)
	}

	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(upstream.executable)))
	if err := os.WriteFile(filepath.Join(i.cache, tool.Name, digest), []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}

	i.bin = t.TempDir()
	if _, err := i.Run(t.Context(), tool, Options{Offline: true}); !errors.Is(err, errRelease) {
		t.Fatalf("expected a cache checksum failure, got %v", err)
	}

	if upstream.requests != 2 {
		t.Fatalf("expected just metadata and initial download, got %d requests", upstream.requests)
	}
}

func TestUpdateKeepsWorkingInstall(t *testing.T) {
	t.Parallel()
	i, tool, upstream := setup(t)

	if _, err := i.Run(t.Context(), tool, Options{}); err != nil {
		t.Fatal(err)
	}

	link := filepath.Join(i.bin, tool.Name)

	before, err := os.Readlink(link)
	if err != nil {
		t.Fatal(err)
	}

	update := Options{Update: true}
	upstream.version = "2.0"
	upstream.executable = "#!/bin/sh\necho jq-2.0\n"
	upstream.corrupt = true

	if _, err := i.Run(t.Context(), tool, update); !errors.Is(err, errRelease) {
		t.Fatalf("expected a checksum failure, got %v", err)
	}

	upstream.corrupt = false
	upstream.executable = "#!/bin/sh\necho jq-12.0\n"

	if _, err := i.Run(t.Context(), tool, update); !errors.Is(err, errRelease) {
		t.Fatalf("expected a version mismatch, got %v", err)
	}

	if after, err := os.Readlink(link); err != nil || after != before {
		t.Fatalf("failed update changed active link: %q, %v", after, err)
	}

	upstream.executable = "#!/bin/sh\necho jq-2.0\n"

	if _, err := i.Run(t.Context(), tool, update); err != nil {
		t.Fatal(err)
	}

	if status, err := i.Run(t.Context(), tool, Options{Check: true}); err != nil || !strings.Contains(status, "2.0") {
		t.Fatalf("check upgraded tool: %q, %v", status, err)
	}

	if _, err := os.Stat(before); err != nil {
		t.Fatalf("previous runtime lost: %v", err)
	}

	upstream.version = "3.0"
	upstream.executable = "#!/bin/sh\necho jq-3.0\n"

	if _, err := i.Run(t.Context(), tool, update); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(before); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("obsolete runtime still present: %v", err)
	}

	if entries, err := os.ReadDir(filepath.Join(i.cache, tool.Name)); err != nil || len(entries) != 2 {
		t.Fatalf("expected only the active download and receipt in cache, got %v, %v", entries, err)
	}
}

func TestInstallRefusesUnmanagedCommands(t *testing.T) {
	t.Parallel()
	i, tool, upstream := setup(t)

	link := filepath.Join(i.bin, tool.Name)
	if err := os.WriteFile(link, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := i.Run(t.Context(), tool, Options{}); !errors.Is(err, errUnmanaged) {
		t.Fatalf("existing file: %v", err)
	}

	i.bin = t.TempDir()
	if err := os.Symlink(link, filepath.Join(i.bin, tool.Name)); err != nil {
		t.Fatal(err)
	}

	if _, err := i.Run(t.Context(), tool, Options{Update: true}); !errors.Is(err, errUnmanaged) {
		t.Fatalf("existing link: %v", err)
	}

	if upstream.requests != 0 {
		t.Fatalf("made %d unexpected requests", upstream.requests)
	}
}
