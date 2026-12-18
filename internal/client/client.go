package client

import (
	"bufio"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/North-web-dev/impersonate-http"
	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"github.com/sc0vu/funda-cli/internal/logging"
)

type HTTPStatusError struct {
	Code   int
	Status string
}

func (e *HTTPStatusError) Error() string { return "request failed: " + e.Status }

// maxBodySize caps a decoded response body (64 MiB), so a compressed
// response cannot expand without bound. A variable so tests can lower it.
var maxBodySize int64 = 64 << 20

type Client struct {
	HTTP *http.Client
}

func NewClient(profile string, timeout time.Duration) (*Client, error) {
	if profile == "" {
		profile = "chrome"
	}

	httpClient, ok := impersonate.NewByName(
		strings.ToLower(profile),
		impersonate.WithTimeout(timeout),
	)
	if !ok {
		return nil, fmt.Errorf("unknown browser profile %q", profile)
	}

	return &Client{HTTP: httpClient}, nil
}

func (c *Client) Get(ctx context.Context, uri string, headers http.Header) ([]byte, error) {
	body, _, err := c.GetFinal(ctx, uri, headers)
	return body, err
}

// GetFinal is Get that also returns the URL the response came from after
// redirects, so a caller can tell a page from a redirect to another one.
func (c *Client) GetFinal(ctx context.Context, uri string, headers http.Header) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
	if err != nil {
		return nil, "", err
	}

	for key, values := range headers {
		for _, value := range values {
			req.Header.Add(key, value)
		}
	}

	log := logging.For(ctx, logging.ComponentClient)
	started := time.Now()
	resp, err := c.HTTP.Do(req)
	if err != nil {
		log.Debug("http request failed", "method", req.Method, "url", uri, "duration", time.Since(started).Round(time.Millisecond).String(), "err", err)
		return nil, "", err
	}
	defer resp.Body.Close()
	log.Debug("http request", "method", req.Method, "url", uri, "status", resp.StatusCode, "duration", time.Since(started).Round(time.Millisecond).String())
	if resp.StatusCode != http.StatusOK {
		return nil, "", &HTTPStatusError{Code: resp.StatusCode, Status: resp.Status}
	}

	resReader, closeReader, err := decodeBody(resp)
	if err != nil {
		return nil, "", err
	}
	defer closeReader()

	// Read one byte past the cap to tell a body of exactly maxBodySize from
	// a larger one.
	body, err := io.ReadAll(io.LimitReader(resReader, maxBodySize+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(body)) > maxBodySize {
		return nil, "", fmt.Errorf("response body from %s exceeds %d bytes", uri, maxBodySize)
	}
	final := uri
	if resp.Request != nil && resp.Request.URL != nil {
		final = resp.Request.URL.String()
	}
	return body, final, nil
}

// decodeBody returns a reader of the decoded response body and a function
// that releases the decoder. Content-Encoding is matched case-insensitively.
func decodeBody(resp *http.Response) (io.Reader, func(), error) {
	noop := func() {}
	if resp.Uncompressed {
		return resp.Body, noop, nil
	}
	contentEncoding := strings.ToLower(strings.TrimSpace(resp.Header.Get("Content-Encoding")))
	switch contentEncoding {
	case "", "identity":
		return resp.Body, noop, nil
	case "gzip", "x-gzip":
		gzReader, err := gzip.NewReader(resp.Body)
		if err != nil {
			return nil, nil, fmt.Errorf("create gzip reader: %w", err)
		}
		return gzReader, func() { gzReader.Close() }, nil
	case "zstd":
		zstdReader, err := zstd.NewReader(resp.Body)
		if err != nil {
			return nil, nil, err
		}
		return zstdReader, zstdReader.Close, nil
	case "br":
		return brotli.NewReader(resp.Body), noop, nil
	case "deflate":
		// HTTP "deflate" is zlib-wrapped (RFC 9110), but some servers send
		// raw DEFLATE. Peek at the header to tell them apart.
		br := bufio.NewReader(resp.Body)
		if hdr, err := br.Peek(2); err == nil && isZlibHeader(hdr) {
			zr, err := zlib.NewReader(br)
			if err != nil {
				return nil, nil, fmt.Errorf("create zlib reader: %w", err)
			}
			return zr, func() { zr.Close() }, nil
		}
		fr := flate.NewReader(br)
		return fr, func() { fr.Close() }, nil
	default:
		return nil, nil, fmt.Errorf("unknown content encoding: %s", contentEncoding)
	}
}

// isZlibHeader reports whether b starts with a zlib header: compression
// method 8 (deflate) and a header checksum divisible by 31.
func isZlibHeader(b []byte) bool {
	return len(b) >= 2 && b[0]&0x0f == 8 && (uint16(b[0])<<8|uint16(b[1]))%31 == 0
}
