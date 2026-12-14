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
	"github.com/ddeville/scripts/tools/internal/devtools/install"
	"github.com/ddeville/scripts/tools/internal/devtools/remote"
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

	catalog, err := devtools.Catalog(runtime.GOARCH)
	if err != nil {
		return fmt.Errorf("load catalog: %w", err)
	}

	tools := make(map[string]devtools.Tool, len(catalog))
	for _, t := range catalog {
		tools[t.Name] = t
	}

	in := bufio.NewReader(os.Stdin)
	out := json.NewEncoder(os.Stdout)

	var (
		t      devtools.Tool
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

		if req.Release == nil {
			t = tools[req.Tool]
			if t.Name == "" {
				return fmt.Errorf("%w: unknown tool %q", os.ErrInvalid, req.Tool)
			}

			target, reply.Status, err = install.Inspect(ctx, home, t)
		} else {
			if target == nil || req.Tool != t.Name || req.Size <= 0 {
				return fmt.Errorf("%w: unexpected artifact", os.ErrInvalid)
			}

			src := &io.LimitedReader{R: in, N: req.Size}
			err = receive(ctx, target, t, *req.Release, src)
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

func receive(ctx context.Context, target *install.Target, tool devtools.Tool, r devtools.Release, src io.Reader) error {
	if err := tool.Validate(r); err != nil {
		return fmt.Errorf("validate release: %w", err)
	}

	const path = "artifact" // The bootstrap created a private working directory.
	if err := r.SaveArtifact(path, src); err != nil {
		return fmt.Errorf("receive artifact: %w", err)
	}
	defer func() { _ = os.Remove(path) }()

	if err := target.Install(ctx, r, path); err != nil {
		return fmt.Errorf("activate %s: %w", tool.Name, err)
	}

	return nil
}
