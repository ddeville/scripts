package remote

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/ddeville/scripts/tools/internal/devtools"
	"github.com/ddeville/scripts/tools/internal/devtools/install"
)

// Request names a catalog entry. A receipt announces an upload of Size bytes.
type Request struct {
	install.ID

	Receipt *devtools.Receipt `json:"receipt,omitempty"`
	Size    int64             `json:"size,omitempty"`
}

// Reply reports a completed operation. Per-package failures leave the channel usable.
type Reply struct {
	Status install.Status `json:"status"`
	Error  string         `json:"error,omitempty"`
}

// Client runs one operation at a time on the same SSH stream.
type Client struct {
	in  *bufio.Reader
	out io.Writer
}

var (
	// ErrStream ends the session if an exchange did not finish.
	ErrStream = errors.New("remote installer stream")
	errRemote = errors.New("remote installer")
)

// Inspect checks ownership and health before the client resolves any downloads.
func (c *Client) Inspect(pkg install.Package) (install.Status, error) {
	status, err := c.exchange(Request{ID: pkg.ID()}, nil)
	if err == nil && status.Problem == "" {
		if _, err := pkg.Version(status.Receipt); err != nil {
			return install.Status{}, fmt.Errorf("%w: invalid inspection: %w", ErrStream, err)
		}
	}

	return status, err
}

// Install sends a verified download or a locally built configuration.
func (c *Client) Install(pkg install.Package, r devtools.Receipt, path string) error {
	f, err := os.Open(path) // #nosec G304 -- The client supplies a local cache or staging path.
	if err != nil {
		return fmt.Errorf("open artifact: %w", err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat artifact: %w", err)
	}

	_, err = c.exchange(Request{ID: pkg.ID(), Receipt: &r, Size: info.Size()}, f)

	return err
}

func (c *Client) exchange(req Request, file *os.File) (install.Status, error) {
	if err := json.NewEncoder(c.out).Encode(req); err != nil {
		return install.Status{}, fmt.Errorf("%w: send request: %w", ErrStream, err)
	}

	if file != nil {
		if _, err := io.CopyN(c.out, file, req.Size); err != nil {
			return install.Status{}, fmt.Errorf("%w: send artifact: %w", ErrStream, err)
		}
	}

	line, err := c.in.ReadSlice('\n')
	if err != nil {
		return install.Status{}, fmt.Errorf("%w: read response: %w", ErrStream, err)
	}

	var reply Reply
	if err := json.Unmarshal(line, &reply); err != nil {
		return install.Status{}, fmt.Errorf("%w: decode response: %w", ErrStream, err)
	}

	if reply.Error != "" {
		return install.Status{}, fmt.Errorf("%w: %s", errRemote, reply.Error)
	}

	return reply.Status, nil
}
