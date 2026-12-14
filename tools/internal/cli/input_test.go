package cli_test

import (
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"time"

	"github.com/ddeville/scripts/tools/internal/cli"
)

func TestCanceledPromptLeavesInputForNextCommand(t *testing.T) {
	t.Parallel()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close(); _ = w.Close() }()

	input, err := cli.NewInput(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = input.Close() }()

	// Release the read even if cancellation is broken.
	guard := time.AfterFunc(3*time.Second, func() { _ = w.Close() })

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	_, err = input.ReadLine(ctx)

	if !guard.Stop() {
		t.Fatal("prompt stayed blocked until the pipe was closed")
	}

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected prompt deadline, got %v", err)
	}

	if _, err := io.WriteString(w, "next\n"); err != nil {
		t.Fatal(err)
	}

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	if data, err := io.ReadAll(r); err != nil || string(data) != "next\n" {
		t.Fatalf("canceled prompt consumed or closed subsequent input: %q, %v", data, err)
	}
}
