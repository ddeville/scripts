// Package download resolves and caches Linux tool releases on any host.
package download

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ddeville/scripts/tools/internal/devtools"
	"github.com/ddeville/scripts/tools/internal/devtools/tool"
)

// Downloader caches releases by target architecture.
type Downloader struct {
	Cache  string
	Client *http.Client
}

// New uses the current user's cache directory.
func New() (*Downloader, error) {
	cache, err := os.UserCacheDir()
	if err != nil {
		return nil, fmt.Errorf("find cache: %w", err)
	}

	return &Downloader{
		Cache:  filepath.Join(cache, "devbox"),
		Client: &http.Client{Timeout: 5 * time.Minute},
	}, nil
}

// Release pins one upstream tag and its SHA-256 digest for each Linux GOARCH.
type Release struct {
	Tag     string            `yaml:"tag"`
	Digests map[string]string `yaml:",inline"`
}

// Receipt selects and validates the artifact for the target machine.
func (r Release) Receipt(t tool.Spec) (devtools.Receipt, error) {
	pin := devtools.Receipt{Tag: r.Tag, Digest: r.Digests[t.GOARCH]}
	if _, err := t.Version(pin); err != nil {
		return devtools.Receipt{}, fmt.Errorf("%s/%s: %w", t.Name, t.GOARCH, err)
	}

	return pin, nil
}

// Fetch returns a verified cache entry or downloads the pinned artifact.
func (d *Downloader) Fetch(ctx context.Context, t tool.Spec, pin devtools.Receipt) (string, error) {
	path := filepath.Join(d.Cache, "linux-"+t.GOARCH, t.Name, strings.TrimPrefix(pin.Digest, "sha256:"))

	cached, err := os.Open(path) // #nosec G304 -- Filename is the validated SHA-256 hex digest.
	if err == nil {
		err = pin.Verify(cached, io.Discard)
		_ = cached.Close()

		if err == nil {
			return path, nil
		}
	}

	url := "https://github.com/" + t.Repo + "/releases/download/" + pin.Tag + "/" + t.Asset(pin.Tag)

	body, err := d.get(ctx, url)
	if err != nil {
		return "", err
	}
	defer func() { _ = body.Close() }()

	if err := pin.SaveArtifact(path, body); err != nil {
		return "", fmt.Errorf("download %s: %w", url, err)
	}

	return path, nil
}

// PruneCache removes older downloads after a successful install.
func PruneCache(path string) {
	dir := filepath.Dir(path)

	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if entry.Name() != filepath.Base(path) && entry.Type().IsRegular() && devtools.ValidDigest("sha256:"+entry.Name()) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

func (d *Downloader) get(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	resp, err := d.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", url, err)
	}

	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("%w: GET %s: %s", tool.ErrRelease, url, resp.Status)
	}

	return resp.Body, nil
}

// Latest resolves every architecture of one tool from the same GitHub release.
func (d *Downloader) Latest(ctx context.Context, variants []tool.Spec) (Release, error) {
	body, err := d.get(ctx, "https://api.github.com/repos/"+variants[0].Repo+"/releases/latest")
	if err != nil {
		return Release{}, err
	}
	defer func() { _ = body.Close() }()

	var data struct {
		Tag    string `json:"tag_name"`
		Assets []struct {
			Name   string `json:"name"`
			Digest string `json:"digest"`
		} `json:"assets"`
	}

	if err := json.NewDecoder(io.LimitReader(body, 4<<20)).Decode(&data); err != nil {
		return Release{}, fmt.Errorf("decode latest release: %w", err)
	}

	r := Release{Tag: data.Tag, Digests: make(map[string]string)}
	for _, t := range variants {
		name := t.Asset(r.Tag)

		for _, asset := range data.Assets {
			if asset.Name == name {
				r.Digests[t.GOARCH] = asset.Digest
				break
			}
		}

		if _, err := r.Receipt(t); err != nil {
			return Release{}, fmt.Errorf("%s %s asset %s: %w", t.Repo, r.Tag, name, err)
		}
	}

	return r, nil
}
