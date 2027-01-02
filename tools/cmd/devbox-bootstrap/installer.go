package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/ddeville/scripts/tools/internal/devtools"
	"github.com/ddeville/scripts/tools/internal/devtools/config"
	"github.com/ddeville/scripts/tools/internal/devtools/config/bundle"
	"github.com/ddeville/scripts/tools/internal/devtools/install"
	"github.com/ddeville/scripts/tools/internal/devtools/remote"
	"github.com/ddeville/scripts/tools/internal/devtools/tool"
	"github.com/ddeville/scripts/tools/internal/devtools/tool/download"
)

type installer struct {
	home      string
	downloads *download.Downloader
	remote    *remote.Client
}

var errCheck = errors.New("check")

type activate func(devtools.Receipt, string) error

func (i *installer) inspect(ctx context.Context, pkg install.Package) (install.Status, activate, error) {
	if i.remote != nil {
		status, err := i.remote.Inspect(pkg)
		if err != nil {
			return install.Status{}, nil, fmt.Errorf("inspect remote installation: %w", err)
		}

		return status, func(r devtools.Receipt, path string) error {
			return i.remote.Install(pkg, r, path)
		}, nil
	}

	target, status, err := install.Inspect(ctx, i.home, pkg)
	if err != nil {
		return install.Status{}, nil, fmt.Errorf("inspect installation: %w", err)
	}

	return status, func(r devtools.Receipt, path string) error {
		return target.Install(ctx, r, path)
	}, nil
}

func checked(pkg install.Package, status install.Status) (string, error) {
	if status.Problem != "" {
		return "", fmt.Errorf("%w: %s", errCheck, status.Problem)
	}

	version, err := pkg.Version(status.Receipt)
	if err != nil {
		return "", fmt.Errorf("check receipt: %w", err)
	}

	return version + " installed", nil
}

func (i *installer) runTool(ctx context.Context, t tool.Spec, pin devtools.Receipt, opts options) (string, error) {
	status, activate, err := i.inspect(ctx, t)
	if err != nil {
		return "", err
	}

	if status.Problem == "" && status.Receipt != pin {
		status.Problem = fmt.Sprintf("installed %s, locked %s", status.Receipt.Tag, pin.Tag)
		if status.Receipt.Tag == pin.Tag {
			status.Problem = "installed digest differs from lockfile"
		}
	}

	if opts.check || status.Problem == "" {
		return checked(t, status)
	}

	if i.downloads == nil {
		i.downloads, err = download.New()
		if err != nil {
			return "", fmt.Errorf("initialize downloads: %w", err)
		}
	}

	path, err := i.downloads.Fetch(ctx, t, pin)
	if err != nil {
		return "", fmt.Errorf("fetch release: %w", err)
	}

	if err := activate(pin, path); err != nil {
		return "", fmt.Errorf("install tool: %w", err)
	}

	download.PruneCache(path)

	return checked(t, install.Status{Receipt: pin})
}

func (i *installer) runConfig(ctx context.Context, spec config.Spec, files bundle.Files, opts options) (string, error) {
	status, activate, err := i.inspect(ctx, spec)
	if err != nil {
		return "", err
	}

	if opts.check {
		return checked(spec, status)
	}

	f, err := os.CreateTemp("", "devbox-config-*.tar.gz")
	if err != nil {
		return "", fmt.Errorf("stage configuration: %w", err)
	}
	defer func() { _ = os.Remove(f.Name()) }()

	r, err := spec.Bundle(ctx, i.home, files, f)
	if err := errors.Join(err, f.Close()); err != nil {
		return "", fmt.Errorf("bundle configuration: %w", err)
	}

	version, err := spec.Version(r)
	if err != nil {
		return "", fmt.Errorf("bundle receipt: %w", err)
	}

	if status.Problem == "" && status.Receipt == r {
		return version + " up to date", nil
	}

	if err := activate(r, f.Name()); err != nil {
		return "", fmt.Errorf("install config: %w", err)
	}

	return "installed " + version, nil
}
