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

// Artifact identifies the files needed for an offline installation.
type Artifact struct {
	Release devtools.Release
	Path    string
	Receipt string
	url     string
}

// Download prepares an offline cache without executing the target binary.
func (d *Downloader) Download(ctx context.Context, t devtools.Tool) (Artifact, error) {
	a, err := d.Resolve(ctx, t, false)
	if err != nil {
		return Artifact{}, err
	}

	if err := d.Fetch(ctx, a); err != nil {
		return Artifact{}, err
	}

	if err := a.Publish(); err != nil {
		return Artifact{}, err
	}

	return a, nil
}

// Resolve reads release metadata so an up-to-date installation can skip the download.
func (d *Downloader) Resolve(ctx context.Context, t devtools.Tool, offline bool) (Artifact, error) {
	dir := filepath.Join(d.Cache, "linux-"+t.GOARCH, t.Name)
	a := Artifact{Receipt: filepath.Join(dir, "latest.json")}

	var err error
	if offline {
		a.Release, err = t.ReadRelease(a.Receipt)
	} else {
		a.Release, err = d.latest(ctx, t)
	}

	if err != nil {
		return Artifact{}, err
	}

	a.Path = filepath.Join(dir, strings.TrimPrefix(a.Release.Digest, "sha256:"))
	if !offline {
		a.url = "https://github.com/" + t.Repo + "/releases/download/" + a.Release.Tag + "/" + t.Asset(a.Release.Tag)
	}

	return a, nil
}

// Fetch verifies the cached bytes or downloads them if Resolve selected an online release.
func (d *Downloader) Fetch(ctx context.Context, a Artifact) error {
	cached, err := os.Open(a.Path) // #nosec G304 -- Filename is the validated SHA-256 hex digest.
	if err == nil {
		err = a.Release.Verify(cached, io.Discard)
		_ = cached.Close()

		if err == nil {
			return nil
		}
	}

	if a.url == "" {
		return fmt.Errorf("cached %s: %w", a.Release.Tag, err)
	}

	body, err := d.get(ctx, a.url)
	if err != nil {
		return err
	}
	defer func() { _ = body.Close() }()

	if err := a.Release.SaveArtifact(a.Path, body); err != nil {
		return fmt.Errorf("download %s: %w", a.url, err)
	}

	return nil
}

// Publish marks the verified download as the one to use offline.
func (a Artifact) Publish() error {
	if err := a.Release.WriteReceipt(a.Receipt); err != nil {
		return fmt.Errorf("save cache receipt: %w", err)
	}

	dir := filepath.Dir(a.Path)

	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if entry.Name() != filepath.Base(a.Path) && entry.Type().IsRegular() && devtools.ValidDigest("sha256:"+entry.Name()) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}

	return nil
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
		return nil, fmt.Errorf("%w: GET %s: %s", devtools.ErrRelease, url, resp.Status)
	}

	return resp.Body, nil
}

func (d *Downloader) latest(ctx context.Context, t devtools.Tool) (devtools.Release, error) {
	body, err := d.get(ctx, "https://api.github.com/repos/"+t.Repo+"/releases/latest")
	if err != nil {
		return devtools.Release{}, err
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
		return devtools.Release{}, fmt.Errorf("decode latest release: %w", err)
	}

	r := devtools.Release{Tag: data.Tag}
	name := t.Asset(r.Tag)

	for _, asset := range data.Assets {
		if asset.Name == name {
			r.Digest = asset.Digest
			if err := t.Validate(r); err != nil {
				return devtools.Release{}, fmt.Errorf("check release: %w", err)
			}

			return r, nil
		}
	}

	return devtools.Release{}, fmt.Errorf("%w: %s %s has no %s", devtools.ErrRelease, t.Repo, r.Tag, name)
}
