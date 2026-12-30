// Command helper installs client-supplied artifacts in an SSH session.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"

	"github.com/ddeville/scripts/tools/internal/devtools"
	"github.com/ddeville/scripts/tools/internal/devtools/arch"
	"github.com/ddeville/scripts/tools/internal/devtools/config"
	"github.com/ddeville/scripts/tools/internal/devtools/install"
	"github.com/ddeville/scripts/tools/internal/devtools/remote"
	"github.com/ddeville/scripts/tools/internal/devtools/tool"
)

func main() {
	if err := serve(context.Background()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func serve(ctx context.Context) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("find remote home: %w", err)
	}

	cpu, err := arch.Parse(runtime.GOARCH)
	if err != nil {
		return fmt.Errorf("detect architecture: %w", err)
	}

	packages := make(map[install.ID]install.Package)

	for _, pkg := range tool.Catalog(cpu) {
		packages[pkg.ID()] = pkg
	}

	bin := config.Bin()
	packages[bin.ID()] = bin

	in := bufio.NewReader(os.Stdin)
	out := json.NewEncoder(os.Stdout)

	var (
		pkg    install.Package
		target *install.Target
	)

	for {
		line, err := in.ReadSlice('\n')
		if errors.Is(err, io.EOF) && len(line) == 0 {
			return nil
		}

		if err != nil {
			return fmt.Errorf("read request: %w", err)
		}

		var req remote.Request
		if err := json.Unmarshal(line, &req); err != nil {
			return fmt.Errorf("decode request: %w", err)
		}

		var reply remote.Reply

		if req.Receipt == nil {
			pkg = packages[req.ID]
			if pkg == nil && req.Kind == "config" && config.ValidName(req.Name) {
				pkg = config.Named(req.Name)
			}

			if pkg == nil || req.Size != 0 {
				return fmt.Errorf("%w: unexpected inspection for %s %q", os.ErrInvalid, req.Kind, req.Name)
			}

			target, reply.Status, err = install.Inspect(ctx, home, pkg)
		} else {
			if target == nil || req.ID != pkg.ID() || req.Size <= 0 {
				return fmt.Errorf("%w: unexpected artifact", os.ErrInvalid)
			}

			src := &io.LimitedReader{R: in, N: req.Size}
			err = receive(ctx, target, pkg, *req.Receipt, src)
			target = nil

			// A disk error can leave part of the upload in front of the next request.
			if _, drainErr := io.Copy(io.Discard, src); drainErr != nil || src.N != 0 {
				return fmt.Errorf("incomplete upload: %w", io.ErrUnexpectedEOF)
			}
		}

		if err != nil {
			reply.Error = err.Error()
		}

		if err := out.Encode(reply); err != nil {
			return fmt.Errorf("send response: %w", err)
		}
	}
}

func receive(ctx context.Context, target *install.Target, pkg install.Package, r devtools.Receipt, src io.Reader) error {
	if _, err := pkg.Version(r); err != nil {
		return fmt.Errorf("validate receipt: %w", err)
	}

	const path = "artifact" // The bootstrap created a private working directory.
	if err := r.SaveArtifact(path, src); err != nil {
		return fmt.Errorf("receive artifact: %w", err)
	}
	defer func() { _ = os.Remove(path) }()

	if err := target.Install(ctx, r, path); err != nil {
		return fmt.Errorf("activate %s: %w", pkg.ID().Name, err)
	}

	return nil
}
