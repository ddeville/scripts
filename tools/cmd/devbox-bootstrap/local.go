package main

import (
	"context"
	"fmt"
	"os"
	"runtime"

	"github.com/ddeville/scripts/tools/internal/devtools"
	"github.com/ddeville/scripts/tools/internal/devtools/download"
	"github.com/ddeville/scripts/tools/internal/devtools/install"
)

type local struct {
	home      string
	downloads *download.Downloader
}

func newLocal() (*local, error) {
	if runtime.GOOS != "linux" {
		return nil, fmt.Errorf("%w: local installation requires Linux", os.ErrInvalid)
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("find home: %w", err)
	}

	d, err := download.New()
	if err != nil {
		return nil, fmt.Errorf("initialize downloads: %w", err)
	}

	return &local{home: home, downloads: d}, nil
}

type options struct {
	check, update, offline bool
}

func (l *local) run(ctx context.Context, t devtools.Tool, opts options) (string, error) {
	target, err := install.Open(l.home, t)
	if err != nil {
		return "", fmt.Errorf("open installation: %w", err)
	}

	installed, checkErr := target.Check(ctx)
	if opts.check || (checkErr == nil && !opts.update) {
		if checkErr != nil {
			return "", fmt.Errorf("check: %w", checkErr)
		}

		return t.Version(installed.Tag) + " installed", nil
	}

	a, err := l.downloads.Resolve(ctx, t, opts.offline)
	if err != nil {
		return "", fmt.Errorf("resolve release: %w", err)
	}

	version := t.Version(a.Release.Tag)
	if checkErr == nil && installed == a.Release {
		return version + " up to date", nil
	}

	if err := l.downloads.Fetch(ctx, a); err != nil {
		return "", fmt.Errorf("fetch release: %w", err)
	}

	staged, err := target.Stage(ctx, a.Release, a.Path)
	if err != nil {
		return "", fmt.Errorf("stage release: %w", err)
	}
	defer staged.Discard()

	if !opts.offline {
		if err := a.Publish(); err != nil {
			return "", fmt.Errorf("update cache: %w", err)
		}
	}

	if err := staged.Activate(); err != nil {
		return "", fmt.Errorf("activate release: %w", err)
	}

	return "installed " + version, nil
}
