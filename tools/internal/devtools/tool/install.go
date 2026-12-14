package tool

import (
	"archive/tar"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ddeville/scripts/tools/internal/devtools"
	"github.com/ddeville/scripts/tools/internal/devtools/install"
)

// ID identifies the executable independently of any matching configuration.
func (t Spec) ID() install.ID { return install.ID{Kind: "tool", Name: t.Name} }

// Layout exposes the staged executable in ~/.local/bin.
func (t Spec) Layout() install.Layout {
	return install.Layout{
		Link:   filepath.Join(".local/bin", t.Name),
		Parent: filepath.Join("tools", t.Name),
		Entry:  filepath.Join("bin", t.Name),
	}
}

// Unpack extracts a raw executable or the selected files from its release archive.
func (t Spec) Unpack(ctx context.Context, r devtools.Receipt, root *os.Root, src *os.File) error {
	extract := func(h *tar.Header, data io.Reader) error {
		name, ok := t.installPath(h.Name)
		if !ok {
			return nil
		}

		return install.ExtractFile(root, name, data, h.FileInfo().Mode().Perm()&0o755)
	}

	asset := t.Asset(r.Tag)
	switch {
	case strings.HasSuffix(asset, ".tar.gz"):
		if err := install.ExtractGzip(src, extract); err != nil {
			return fmt.Errorf("extract %s: %w", asset, err)
		}
	case strings.HasSuffix(asset, ".tar.xz"):
		cmd := exec.CommandContext(ctx, "xz", "-dc")
		cmd.Stdin = src

		stream, err := cmd.StdoutPipe()
		if err != nil {
			return fmt.Errorf("open xz stream: %w", err)
		}

		if err := cmd.Start(); err != nil {
			return fmt.Errorf("start xz: %w", err)
		}

		err = install.ExtractTar(stream, extract)
		_ = stream.Close()

		if waitErr := cmd.Wait(); err != nil || waitErr != nil {
			return fmt.Errorf("extract tar.xz: %w", errors.Join(err, waitErr))
		}

	default:
		if err := install.ExtractFile(root, t.Layout().Entry, src, 0o755); err != nil {
			return fmt.Errorf("stage %s: %w", asset, err)
		}
	}

	return nil
}

func (t Spec) installPath(name string) (string, bool) {
	name = strings.TrimPrefix(name, "./")

	switch t.PackageRoot {
	case "":
		return t.Layout().Entry, filepath.Base(name) == t.Name
	case ".":
		return name, true
	default:
		return strings.CutPrefix(name, t.PackageRoot+"/")
	}
}

// Verify checks required files and the version reported by the staged executable.
func (t Spec) Verify(ctx context.Context, dir, version string) error {
	for _, name := range t.Required {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("check %s package: %w", t.Name, err)
		}
	}

	// Some version commands initialize logs or sockets in the user's profile.
	home, err := os.MkdirTemp("", "devbox-check-*")
	if err != nil {
		return fmt.Errorf("create check directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(home) }()

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	executable := filepath.Join(dir, t.Layout().Entry)
	arg := cmp.Or(t.VersionArg, "--version")
	cmd := exec.CommandContext(ctx, executable, arg) // #nosec G204 -- Fixed catalog command in the tool's private installation.
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "XDG_RUNTIME_DIR=" + home, "TMPDIR=" + home, "PATH=/usr/bin:/bin"}

	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("run %s %s: %w", t.Name, arg, err)
	}

	for field := range strings.FieldsSeq(string(out)) {
		if t.normalizeVersion(field) == version {
			return nil
		}
	}

	return fmt.Errorf("%w: %s did not report version %s", ErrRelease, t.Name, version)
}
