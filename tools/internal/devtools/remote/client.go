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

// A Request inspects a tool or installs its release. Only installation
// requests carry a release and are followed by Size bytes of artifact data.
type Request struct {
	Tool    string            `json:"tool"`
	Release *devtools.Release `json:"release,omitempty"`
	Size    int64             `json:"size,omitempty"`
}

// Reply reports a completed operation. Per-tool failures leave the channel usable.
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
func (c *Client) Inspect(t devtools.Tool) (install.Status, error) {
	status, err := c.exchange(Request{Tool: t.Name}, nil)
	if err == nil && status.Problem == "" {
		if err := t.Validate(status.Release); err != nil {
			return install.Status{}, fmt.Errorf("%w: invalid inspection: %w", ErrStream, err)
		}
	}

	return status, err
}

// Install sends the locally verified artifact for the inspected tool.
func (c *Client) Install(t devtools.Tool, r devtools.Release, path string) error {
	f, err := os.Open(path) // #nosec G304 -- Verified artifact in the client's download cache.
	if err != nil {
		return fmt.Errorf("open artifact: %w", err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat artifact: %w", err)
	}

	_, err = c.exchange(Request{Tool: t.Name, Release: &r, Size: info.Size()}, f)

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
