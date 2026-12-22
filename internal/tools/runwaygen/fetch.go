package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"time"
)

const (
	airportsFile = "airports.csv"
	runwaysFile  = "runways.csv"

	// defaultHost is the one host the generator will talk to unless a test
	// builds a fetcher with another.
	defaultHost = "davidmegginson.github.io"

	// clientTimeout covers a whole request including reading the body. The
	// larger file is 13 MB.
	clientTimeout = 2 * time.Minute

	// maxDownload is the most one file may be. The two real ones are 13 MB
	// and 4 MB, so this stops a wrong URL from filling the disk or memory
	// without ever refusing the real thing.
	maxDownload = 64 << 20

	// userAgent names the tool and nothing else about whoever runs it.
	userAgent = "uscope-runwaygen"
)

var (
	// ErrBase means a download URL that is not https or not on an allowed
	// host, whether it was given or arrived in a redirect.
	ErrBase = errors.New(name + ": refusing the url")

	// ErrStatus means the server answered with something other than 200.
	ErrStatus = errors.New(name + ": unexpected http status")

	// ErrTooLarge means a download past the size cap.
	ErrTooLarge = errors.New(name + ": download is larger than the cap")
)

// fetcher downloads the CSVs. The allow list and the cap are fields so a test
// can aim one at a local TLS server and shrink the cap.
type fetcher struct {
	client   *http.Client
	hosts    []string
	maxBytes int64
}

// newFetcher returns the fetcher the real run uses.
func newFetcher() *fetcher {
	return &fetcher{
		client:   &http.Client{Timeout: clientTimeout},
		hosts:    []string{defaultHost},
		maxBytes: maxDownload,
	}
}

// allow refuses a URL that is not https on an allowed host. The host is
// compared whole, port included.
func (f *fetcher) allow(target *url.URL) error {
	if target.Scheme != "https" || !slices.Contains(f.hosts, target.Host) {
		return fmt.Errorf("%w: %s", ErrBase, target.Redacted())
	}

	return nil
}

// open starts the download of one file under base and returns its body, which
// the caller closes. Reading past the cap fails with ErrTooLarge.
func (f *fetcher) open(ctx context.Context, base, file string) (io.ReadCloser, error) {
	parsed, err := url.Parse(base)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBase, err)
	}

	parsed = parsed.JoinPath(file) //nolint:gosec // file is a constant; allow checks the host.

	if err := f.allow(parsed); err != nil {
		return nil, err
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("building the request for %s: %w", file, err)
	}

	request.Header.Set("User-Agent", userAgent)

	// A redirect is checked against the same list, or an allowed host could
	// send the download anywhere. The client is copied so the shared one a
	// test passes in keeps its own policy.
	client := *f.client
	client.CheckRedirect = func(next *http.Request, _ []*http.Request) error { return f.allow(next.URL) }

	response, err := client.Do(request) //nolint:gosec // the URL is checked against the allow list above.
	if err != nil {
		return nil, fmt.Errorf("downloading %s: %w", file, err)
	}

	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close()

		return nil, fmt.Errorf("%w: %s answered %s", ErrStatus, file, response.Status)
	}

	return &capped{body: response.Body, left: f.maxBytes}, nil
}

// capped fails a read once more than the allowed bytes have come through.
type capped struct {
	body io.ReadCloser
	left int64
}

// Read passes the read through and counts it.
func (c *capped) Read(buf []byte) (int, error) {
	count, err := c.body.Read(buf)

	c.left -= int64(count)
	if c.left < 0 {
		return count, ErrTooLarge
	}

	return count, err //nolint:wrapcheck // io.EOF has to reach the reader as it is.
}

// Close closes the underlying body.
func (c *capped) Close() error { return c.body.Close() } //nolint:wrapcheck // the body's own error, unchanged.
