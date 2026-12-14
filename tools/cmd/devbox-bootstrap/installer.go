package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/ddeville/scripts/tools/internal/devtools"
	"github.com/ddeville/scripts/tools/internal/devtools/download"
	"github.com/ddeville/scripts/tools/internal/devtools/install"
	"github.com/ddeville/scripts/tools/internal/devtools/remote"
)

type installer struct {
	home      string
	downloads *download.Downloader
	remote    *remote.Client
}

var errCheck = errors.New("check")

func (i *installer) managedTools(tools []devtools.Tool) []string {
	var names []string

	for _, tool := range tools {
		target, err := install.Open(i.home, tool)
		if err == nil && target.Managed() {
			names = append(names, tool.Name)
		}
	}

	return names
}

func (i *installer) run(ctx context.Context, t devtools.Tool, opts options) (string, error) {
	var (
		target *install.Target
		status install.Status
		err    error
	)

	if i.remote != nil {
		status, err = i.remote.Inspect(t)
	} else {
		target, status, err = install.Inspect(ctx, i.home, t)
	}

	if err != nil {
		return "", fmt.Errorf("open installation: %w", err)
	}

	if opts.check || (status.Problem == "" && !opts.update) {
		if status.Problem != "" {
			return "", fmt.Errorf("%w: %s", errCheck, status.Problem)
		}

		return t.Version(status.Release.Tag) + " installed", nil
	}

	a, err := i.downloads.Resolve(ctx, t, opts.offline)
	if err != nil {
		return "", fmt.Errorf("resolve release: %w", err)
	}

	version := t.Version(a.Release.Tag)
	if status.Problem == "" && status.Release == a.Release {
		return version + " up to date", nil
	}

	if err := i.downloads.Fetch(ctx, a); err != nil {
		return "", fmt.Errorf("fetch release: %w", err)
	}

	if i.remote != nil {
		err = i.remote.Install(t, a.Release, a.Path)
	} else {
		err = target.Install(ctx, a.Release, a.Path)
	}

	if err != nil {
		return "", fmt.Errorf("install release: %w", err)
	}

	if !opts.offline {
		if err := a.Publish(); err != nil {
			return "", fmt.Errorf("installed %s but could not update cache: %w", version, err)
		}
	}

	return "installed " + version, nil
}
