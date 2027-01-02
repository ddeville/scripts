// Package devtools provides artifact receipts and checksum verification shared by tools and configurations.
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

// Receipt identifies an artifact by digest. Downloads also carry an upstream tag.
type Receipt struct {
	Tag    string `json:"tag,omitempty"`
	Digest string `json:"digest"`
}

var (
	validDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	errChecksum = errors.New("SHA-256 mismatch")
)

// ValidDigest reports whether a checksum is a SHA-256 digest.
func ValidDigest(value string) bool {
	return validDigest.MatchString(value)
}

// ReadReceipt reads the metadata for subsequent validation by its owner.
func ReadReceipt(path string) (Receipt, error) {
	var r Receipt

	data, err := os.ReadFile(path) // #nosec G304 -- Installer receipt in the user's release or cache directory.
	if err != nil {
		return r, fmt.Errorf("read receipt: %w", err)
	}

	if err := json.Unmarshal(data, &r); err != nil {
		return r, fmt.Errorf("decode receipt: %w", err)
	}

	return r, nil
}

// WriteReceipt publishes the artifact metadata atomically.
func (r Receipt) WriteReceipt(path string) error {
	return WriteFile(path, func(w io.Writer) error { return json.NewEncoder(w).Encode(r) })
}

// SaveArtifact writes an artifact only if it matches the receipt.
func (r Receipt) SaveArtifact(path string, src io.Reader) error {
	return WriteFile(path, func(w io.Writer) error { return r.Verify(src, w) })
}

// Verify checks the receipt digest while copying src to dst.
func (r Receipt) Verify(src io.Reader, dst io.Writer) error {
	hash := sha256.New()
	if _, err := io.Copy(io.MultiWriter(dst, hash), src); err != nil {
		return fmt.Errorf("read artifact: %w", err)
	}

	if fmt.Sprintf("sha256:%x", hash.Sum(nil)) != r.Digest {
		return errChecksum
	}

	return nil
}

// WriteFile atomically publishes a lockfile, receipt or verified artifact.
func WriteFile(path string, write func(io.Writer) error) error {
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
