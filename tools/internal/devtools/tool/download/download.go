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

// Artifact identifies a release and its local cache path.
type Artifact struct {
	Receipt devtools.Receipt
	Version string
	Path    string
	url     string
}

// Resolve reads release metadata so an up-to-date installation can skip the download.
func (d *Downloader) Resolve(ctx context.Context, t tool.Spec) (Artifact, error) {
	r, err := d.latest(ctx, t)
	if err != nil {
		return Artifact{}, fmt.Errorf("resolve %s: %w", t.Name, err)
	}

	version, err := t.Version(r)
	if err != nil {
		return Artifact{}, fmt.Errorf("validate %s release: %w", t.Name, err)
	}

	return Artifact{
		Receipt: r,
		Version: version,
		Path:    filepath.Join(d.Cache, "linux-"+t.GOARCH, t.Name, strings.TrimPrefix(r.Digest, "sha256:")),
		url:     "https://github.com/" + t.Repo + "/releases/download/" + r.Tag + "/" + t.Asset(r.Tag),
	}, nil
}

// Fetch reuses a verified cache entry or downloads the release.
func (d *Downloader) Fetch(ctx context.Context, a Artifact) error {
	cached, err := os.Open(a.Path) // #nosec G304 -- Filename is the validated SHA-256 hex digest.
	if err == nil {
		err = a.Receipt.Verify(cached, io.Discard)
		_ = cached.Close()

		if err == nil {
			return nil
		}
	}

	body, err := d.get(ctx, a.url)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()

	if err := a.Receipt.SaveArtifact(a.Path, body); err != nil {
		return fmt.Errorf("download %s: %w", a.url, err)
	}

	return nil
}

// PruneCache removes older downloads after a successful install.
func (a Artifact) PruneCache() {
	dir := filepath.Dir(a.Path)

	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if entry.Name() != filepath.Base(a.Path) && entry.Type().IsRegular() && devtools.ValidDigest("sha256:"+entry.Name()) {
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

func (d *Downloader) latest(ctx context.Context, t tool.Spec) (devtools.Receipt, error) {
	body, err := d.get(ctx, "https://api.github.com/repos/"+t.Repo+"/releases/latest")
	if err != nil {
		return devtools.Receipt{}, err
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
		return devtools.Receipt{}, fmt.Errorf("decode latest release: %w", err)
	}

	r := devtools.Receipt{Tag: data.Tag}
	name := t.Asset(r.Tag)

	for _, asset := range data.Assets {
		if asset.Name == name {
			r.Digest = asset.Digest

			return r, nil
		}
	}

	return devtools.Receipt{}, fmt.Errorf("%w: %s %s has no %s", tool.ErrRelease, t.Repo, r.Tag, name)
}
