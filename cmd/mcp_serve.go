package cmd

import (
	"context"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpStopWait is how long a closing server waits for scrapes to save. The next
// scrape of a studio that was cut off anyway walks its whole listing.
const mcpStopWait = 30 * time.Second

// serveMCP runs s until the client closes in or ctx ends, then stops the jobs
// and the calls still running and waits up to wait for them to finish.
func serveMCP(ctx context.Context, s *mcp.Server, jobs *jobRegistry, in io.ReadCloser, out io.Writer, wait time.Duration) error {
	r := &endReader{ReadCloser: in, ended: make(chan struct{})}
	ran := make(chan error, 1)
	go func() { ran <- s.Run(ctx, &mcp.IOTransport{Reader: r, Writer: openWriter{out}}) }()

	var err error
	returned := false
	select {
	case err = <-ran:
		returned = true
	case <-r.ended:
	case <-ctx.Done():
	}
	timeout := time.NewTimer(wait)
	defer timeout.Stop()
	stopped := jobs.close()
	for !returned || stopped != nil {
		select {
		case err = <-ran:
			returned = true
		case <-stopped:
			stopped = nil
		case <-timeout.C:
			return fmt.Errorf("work was still running %s after the server was told to stop; leaving it unfinished", wait)
		}
	}
	return err
}

// endReader says when reading ended, which the SDK tells only once every call
// has returned.
type endReader struct {
	io.ReadCloser
	once  sync.Once
	ended chan struct{}
}

func (r *endReader) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if err != nil {
		r.once.Do(func() { close(r.ended) })
	}
	return n, err
}

// openWriter keeps stdout open when the SDK is done with it.
type openWriter struct{ io.Writer }

func (openWriter) Close() error { return nil }
