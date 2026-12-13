package devtools

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
)

// Release is the receipt stored with both a download and an installation.
type Release struct {
	Tag    string `json:"tag"`
	Digest string `json:"digest"`
}

var (
	validVersion = regexp.MustCompile(`^[0-9][a-zA-Z0-9._+-]*$`)
	validDigest  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// ErrRelease indicates invalid upstream or cached release data.
var ErrRelease = errors.New("invalid release")

// ValidDigest reports whether a checksum is a SHA-256 release digest.
func ValidDigest(value string) bool {
	return validDigest.MatchString(value)
}

// Validate checks the release before its tag and digest are used in paths.
func (t Tool) Validate(r Release) error {
	if !validVersion.MatchString(t.Version(r.Tag)) || !ValidDigest(r.Digest) {
		return fmt.Errorf("%w: expected a tag and SHA-256 digest", ErrRelease)
	}

	return nil
}

// ReadRelease loads and validates a receipt.
func (t Tool) ReadRelease(path string) (Release, error) {
	var r Release

	data, err := os.ReadFile(path) // #nosec G304 -- Installer receipt in the user's release or cache directory.
	if err != nil {
		return r, fmt.Errorf("read release: %w", err)
	}

	if err := json.Unmarshal(data, &r); err != nil {
		return r, fmt.Errorf("decode release: %w", err)
	}

	return r, t.Validate(r)
}

// WriteReceipt publishes the release metadata atomically.
func (r Release) WriteReceipt(path string) error {
	return writeFile(path, func(w io.Writer) error { return json.NewEncoder(w).Encode(r) })
}

// SaveArtifact writes a download only if it matches the release digest.
func (r Release) SaveArtifact(path string, src io.Reader) error {
	return writeFile(path, func(w io.Writer) error { return r.Verify(src, w) })
}

// Verify checks the release digest while copying src to dst.
func (r Release) Verify(src io.Reader, dst io.Writer) error {
	hash := sha256.New()
	if _, err := io.Copy(io.MultiWriter(dst, hash), src); err != nil {
		return fmt.Errorf("read artifact: %w", err)
	}

	if fmt.Sprintf("sha256:%x", hash.Sum(nil)) != r.Digest {
		return fmt.Errorf("%w: SHA-256 mismatch", ErrRelease)
	}

	return nil
}

func writeFile(path string, write func(io.Writer) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create directory: %w", err)
	}

	f, err := os.CreateTemp(dir, ".devbox-*")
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
