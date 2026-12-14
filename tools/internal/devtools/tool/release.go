package tool

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/ddeville/scripts/tools/internal/devtools"
)

var (
	// ErrRelease indicates invalid upstream or cached release data.
	ErrRelease   = errors.New("invalid release")
	validVersion = regexp.MustCompile(`^[0-9][a-zA-Z0-9._+-]*$`)
)

// Version validates the receipt before its tag or digest is used in a path.
func (t Spec) Version(r devtools.Receipt) (string, error) {
	version := t.normalizeVersion(r.Tag)
	if !validVersion.MatchString(version) || !devtools.ValidDigest(r.Digest) {
		return "", fmt.Errorf("%w: expected a tag and SHA-256 digest", ErrRelease)
	}

	return version, nil
}

func (t Spec) normalizeVersion(value string) string {
	return strings.TrimPrefix(strings.TrimPrefix(value, t.TagPrefix), "v")
}

// Asset returns the upstream filename for a release tag.
func (t Spec) Asset(tag string) string {
	return strings.ReplaceAll(t.Pattern, "{version}", t.normalizeVersion(tag))
}
