package devtools

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Installer manages each tool independently under the current user's home.
type Installer struct {
	bin, tools, cache string
	client            *http.Client
}

// New resolves the local installation paths without creating them.
func New() (*Installer, error) {
	if runtime.GOOS != "linux" {
		return nil, fmt.Errorf("%w: local devbox installations require Linux", os.ErrInvalid)
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("find home: %w", err)
	}

	cache, err := os.UserCacheDir()
	if err != nil {
		return nil, fmt.Errorf("find cache: %w", err)
	}

	return &Installer{
		bin:    filepath.Join(home, ".local", "bin"),
		tools:  filepath.Join(home, ".local", "share", "devbox", "tools"),
		cache:  filepath.Join(cache, "devbox", "linux-"+runtime.GOARCH),
		client: &http.Client{Timeout: 5 * time.Minute},
	}, nil
}

// Options selects the work to do. The zero value installs missing or broken tools.
type Options struct {
	Check, Update, Offline bool
}

var (
	errMissing   = errors.New("not installed")
	errUnmanaged = errors.New("not managed by devbox")
)

// Run checks a single tool and returns a short description of the result.
func (i *Installer) Run(ctx context.Context, t Tool, opts Options) (string, error) {
	link := filepath.Join(i.bin, t.Name)
	parent := filepath.Join(i.tools, t.Name)

	current, err := managedDir(link, parent)
	if err != nil {
		return "", err
	}

	installed, checkErr := t.inspect(ctx, current)
	if opts.Check || (checkErr == nil && !opts.Update) {
		if checkErr != nil {
			return "", checkErr
		}

		return t.version(installed.Tag) + " installed", nil
	}

	latest := filepath.Join(i.cache, t.Name, "latest.json")

	var next release
	if opts.Offline {
		next, err = t.readRelease(latest)
	} else {
		next, err = i.latest(ctx, t)
	}

	if err != nil {
		return "", err
	}

	version := t.version(next.Tag)
	if checkErr == nil && installed == next {
		return version + " up to date", nil
	}

	artifact, err := i.artifact(ctx, t, next, opts.Offline)
	if err != nil {
		return "", err
	}

	if err := os.MkdirAll(parent, 0o700); err != nil {
		return "", fmt.Errorf("create tools directory: %w", err)
	}

	older, _ := os.ReadDir(parent)

	dir, err := os.MkdirTemp(parent, version+"-")
	if err != nil {
		return "", fmt.Errorf("stage installation: %w", err)
	}

	active := false
	defer func() {
		if !active {
			_ = os.RemoveAll(dir)
		}
	}()

	if err := t.unpack(ctx, artifact, dir); err != nil {
		return "", err
	}

	if err := t.verify(ctx, dir, version); err != nil {
		return "", err
	}

	receipt := func(w io.Writer) error { return json.NewEncoder(w).Encode(next) }
	if err := writeFile(filepath.Join(dir, "release.json"), receipt); err != nil {
		return "", err
	}

	if !opts.Offline {
		if err := writeFile(latest, receipt); err != nil {
			return "", err
		}
	}

	if err := activate(link, dir, current); err != nil {
		return "", err
	}

	active = true

	t.prune(parent, older, current)
	pruneDownloads(artifact)

	return "installed " + version, nil
}

// Keep the previous runtime for open sessions. Only prune installations
// with a matching receipt that existed before we staged this update.
func (t Tool) prune(parent string, older []os.DirEntry, current string) {
	for _, entry := range older {
		dir := filepath.Join(parent, entry.Name())
		if !entry.IsDir() || dir == current {
			continue
		}

		r, err := t.readRelease(filepath.Join(dir, "release.json"))
		if err == nil && strings.HasPrefix(entry.Name(), t.version(r.Tag)+"-") {
			_ = os.RemoveAll(dir)
		}
	}
}

// Only links to this tool's own version directories belong to the installer.
func managedDir(link, parent string) (string, error) {
	target, err := os.Readlink(link)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}

	dir := filepath.Dir(filepath.Dir(target))
	if err != nil || filepath.Dir(dir) != parent || filepath.Join(dir, "bin", filepath.Base(link)) != target {
		return "", fmt.Errorf("%s: %w", link, errUnmanaged)
	}

	return dir, nil
}

func activate(link, dir, current string) error {
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		return fmt.Errorf("create bin directory: %w", err)
	}

	target := filepath.Join(dir, "bin", filepath.Base(link))
	if current == "" {
		if err := os.Symlink(target, link); err != nil {
			return fmt.Errorf("link executable: %w", err)
		}

		return nil
	}

	tmp := link + "." + rand.Text()
	if err := os.Symlink(target, tmp); err != nil {
		return fmt.Errorf("stage symlink: %w", err)
	}
	defer func() { _ = os.Remove(tmp) }()

	if dest, err := managedDir(link, filepath.Dir(dir)); err != nil || dest != current {
		return fmt.Errorf("%w: %s changed during installation", os.ErrExist, link)
	}

	if err := os.Rename(tmp, link); err != nil {
		return fmt.Errorf("switch version: %w", err)
	}

	return nil
}

func (t Tool) inspect(ctx context.Context, dir string) (release, error) {
	if dir == "" {
		return release{}, errMissing
	}

	r, err := t.readRelease(filepath.Join(dir, "release.json"))
	if err != nil {
		return release{}, err
	}

	return r, t.verify(ctx, dir, t.version(r.Tag))
}

func (t Tool) verify(ctx context.Context, dir, version string) error {
	for _, name := range t.required {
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

	executable := filepath.Join(dir, "bin", t.Name)
	arg := cmp.Or(t.versionArg, "--version")
	cmd := exec.CommandContext(ctx, executable, arg) // #nosec G204 -- Fixed catalog command in the tool's private installation.
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + home, "XDG_RUNTIME_DIR=" + home, "TMPDIR=" + home, "PATH=/usr/bin:/bin"}

	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("run %s %s: %w", t.Name, arg, err)
	}

	for field := range strings.FieldsSeq(string(out)) {
		if t.version(field) == version {
			return nil
		}
	}

	return fmt.Errorf("%w: %s did not report version %s", errRelease, t.Name, version)
}
