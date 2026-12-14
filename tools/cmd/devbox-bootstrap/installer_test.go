package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/ddeville/scripts/tools/internal/devtools"
	"github.com/ddeville/scripts/tools/internal/devtools/download"
)

type testRelease struct {
	tag, executable string
}

func (r testRelease) RoundTrip(req *http.Request) (*http.Response, error) {
	body := r.executable
	if req.URL.Host == "api.github.com" {
		body = fmt.Sprintf(`{"tag_name":%q,"assets":[{"name":"demo","digest":"sha256:%x"}]}`,
			r.tag, sha256.Sum256([]byte(r.executable)))
	}

	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestOfflineInstallSurvivesFailedUpdate(t *testing.T) {
	t.Parallel()

	tool := devtools.Tool{Name: "demo", Repo: "example/demo", Pattern: "demo", GOARCH: "arm64"}

	source := download.Downloader{
		Cache:  t.TempDir(),
		Client: &http.Client{Transport: testRelease{"v1", "#!/bin/sh\necho 1\n"}},
	}
	if _, err := source.Download(t.Context(), tool); err != nil {
		t.Fatal(err)
	}

	target := installer{
		home:      t.TempDir(),
		downloads: &download.Downloader{Cache: t.TempDir()},
	}
	if err := os.CopyFS(target.downloads.Cache, os.DirFS(source.Cache)); err != nil {
		t.Fatal(err)
	}

	if _, err := target.run(t.Context(), tool, options{offline: true}); err != nil {
		t.Fatal(err)
	}

	// The download matches its checksum but the binary reports the wrong version.
	target.downloads.Client = &http.Client{Transport: testRelease{"v2", "#!/bin/sh\necho 1\n# broken\n"}}
	if _, err := target.run(t.Context(), tool, options{update: true}); !errors.Is(err, devtools.ErrRelease) {
		t.Fatalf("expected a version mismatch, got %v", err)
	}

	if _, err := target.run(t.Context(), tool, options{check: true}); err != nil {
		t.Fatalf("lost the working installation: %v", err)
	}

	target.home = t.TempDir()
	if _, err := target.run(t.Context(), tool, options{offline: true}); err != nil {
		t.Fatalf("lost the working download: %v", err)
	}
}
