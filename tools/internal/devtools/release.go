package devtools

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type release struct {
	Tag    string `json:"tag"`
	Digest string `json:"digest"`
}

var (
	validVersion = regexp.MustCompile(`^[0-9][a-zA-Z0-9._+-]*$`)
	validDigest  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	errRelease   = errors.New("invalid release")
)

func (t Tool) validate(r release) error {
	if !validVersion.MatchString(t.version(r.Tag)) || !validDigest.MatchString(r.Digest) {
		return fmt.Errorf("%w: expected a tag and SHA-256 digest", errRelease)
	}

	return nil
}

func (t Tool) readRelease(path string) (release, error) {
	var r release

	data, err := os.ReadFile(path) // #nosec G304 -- Installer receipt in the user's release or cache directory.
	if err != nil {
		return r, fmt.Errorf("read release: %w", err)
	}

	if err := json.Unmarshal(data, &r); err != nil {
		return r, fmt.Errorf("decode release: %w", err)
	}

	return r, t.validate(r)
}

func (i *Installer) get(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	resp, err := i.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", url, err)
	}

	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("%w: GET %s: %s", errRelease, url, resp.Status)
	}

	return resp.Body, nil
}

func (i *Installer) latest(ctx context.Context, t Tool) (release, error) {
	body, err := i.get(ctx, "https://api.github.com/repos/"+t.repo+"/releases/latest")
	if err != nil {
		return release{}, err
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
		return release{}, fmt.Errorf("decode latest release: %w", err)
	}

	r := release{Tag: data.Tag}
	name := t.asset(r.Tag)

	for _, asset := range data.Assets {
		if asset.Name == name {
			r.Digest = asset.Digest
			return r, t.validate(r)
		}
	}

	return release{}, fmt.Errorf("%w: %s %s has no %s", errRelease, t.repo, r.Tag, name)
}

func (r release) verify(src io.Reader, dst io.Writer) error {
	hash := sha256.New()
	if _, err := io.Copy(io.MultiWriter(dst, hash), src); err != nil {
		return fmt.Errorf("read artifact: %w", err)
	}

	if fmt.Sprintf("sha256:%x", hash.Sum(nil)) != r.Digest {
		return fmt.Errorf("%w: SHA-256 mismatch", errRelease)
	}

	return nil
}

func pruneDownloads(keep string) {
	dir := filepath.Dir(keep)

	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if entry.Name() != filepath.Base(keep) && entry.Type().IsRegular() && validDigest.MatchString("sha256:"+entry.Name()) {
			_ = os.Remove(filepath.Join(dir, entry.Name()))
		}
	}
}

// Cache by digest so a failed transfer cannot replace a usable download.
func (i *Installer) artifact(ctx context.Context, t Tool, r release, offline bool) (string, error) {
	file := filepath.Join(i.cache, t.Name, strings.TrimPrefix(r.Digest, "sha256:"))

	cached, err := os.Open(file) // #nosec G304 -- Filename is the validated SHA-256 hex digest.
	if err == nil {
		err = r.verify(cached, io.Discard)
		_ = cached.Close()

		if err == nil {
			return file, nil
		}
	}

	asset := t.asset(r.Tag)
	if offline {
		return "", fmt.Errorf("cached %s: %w", asset, err)
	}

	url := "https://github.com/" + t.repo + "/releases/download/" + r.Tag + "/" + asset

	body, err := i.get(ctx, url)
	if err != nil {
		return "", err
	}

	defer func() { _ = body.Close() }()

	if err := writeFile(file, func(dst io.Writer) error { return r.verify(body, dst) }); err != nil {
		return "", fmt.Errorf("download %s: %w", url, err)
	}

	return file, nil
}

func writeFile(path string, write func(io.Writer) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create directory: %w", err)
	}

	f, err := os.CreateTemp(dir, ".download-*")
	if err != nil {
		return fmt.Errorf("create temporary file: %w", err)
	}
	defer func() { _ = os.Remove(f.Name()) }()

	err = write(f)
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return fmt.Errorf("write temporary file: %w", errors.Join(err, closeErr))
	}

	if err := os.Rename(f.Name(), path); err != nil {
		return fmt.Errorf("publish file: %w", err)
	}

	return nil
}
