package client

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"
)

const payload = "<html>hallo funda</html>"

func encode(t *testing.T, enc string, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	switch enc {
	case "gzip":
		w := gzip.NewWriter(&buf)
		w.Write(data)
		w.Close()
	case "br":
		w := brotli.NewWriter(&buf)
		w.Write(data)
		w.Close()
	case "deflate":
		w := zlib.NewWriter(&buf)
		w.Write(data)
		w.Close()
	case "raw-deflate":
		w, _ := flate.NewWriter(&buf, flate.DefaultCompression)
		w.Write(data)
		w.Close()
	default:
		buf.Write(data)
	}
	return buf.Bytes()
}

// serve answers every request with body and the given Content-Encoding and
// returns a client and the server URL.
func serve(t *testing.T, contentEncoding string, body []byte) (*Client, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if contentEncoding != "" {
			w.Header().Set("Content-Encoding", contentEncoding)
		}
		w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return &Client{HTTP: srv.Client()}, srv.URL
}

// explicit Accept-Encoding stops net/http from decoding gzip itself, so
// the client's own decoders run.
var acceptAll = http.Header{"Accept-Encoding": {"gzip, deflate, br, zstd"}}

func TestGetDecodesBody(t *testing.T) {
	cases := []struct{ name, header, enc string }{
		{"gzip", "gzip", "gzip"},
		{"gzip upper case and spaces", " GZIP ", "gzip"},
		{"brotli", "br", "br"},
		{"deflate zlib", "deflate", "deflate"},
		{"deflate raw", "Deflate", "raw-deflate"},
		{"identity", "identity", ""},
		{"none", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, u := serve(t, tc.header, encode(t, tc.enc, []byte(payload)))
			got, err := c.Get(context.Background(), u, acceptAll)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != payload {
				t.Fatalf("body = %q, want %q", got, payload)
			}
		})
	}
}

// Without an explicit Accept-Encoding, net/http decodes gzip itself and
// sets resp.Uncompressed; the body must still be returned.
func TestGetTransportDecodedGzip(t *testing.T) {
	c, u := serve(t, "gzip", encode(t, "gzip", []byte(payload)))
	got, err := c.Get(context.Background(), u, nil)
	if err != nil || string(got) != payload {
		t.Fatalf("body = %q, err %v", got, err)
	}
}

func TestGetUnknownEncoding(t *testing.T) {
	c, u := serve(t, "compress", []byte(payload))
	if _, err := c.Get(context.Background(), u, acceptAll); err == nil || !strings.Contains(err.Error(), "unknown content encoding") {
		t.Fatalf("err = %v, want unknown content encoding", err)
	}
}

func TestGetOversizeBody(t *testing.T) {
	old := maxBodySize
	maxBodySize = 1024
	t.Cleanup(func() { maxBodySize = old })

	big := bytes.Repeat([]byte("a"), 4096)
	for _, enc := range []string{"", "gzip"} {
		c, u := serve(t, enc, encode(t, enc, big))
		if _, err := c.Get(context.Background(), u, acceptAll); err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Errorf("%q: err = %v, want size error", enc, err)
		}
	}
	c, u := serve(t, "", big[:1024])
	if got, err := c.Get(context.Background(), u, acceptAll); err != nil || len(got) != 1024 {
		t.Errorf("body at the cap: %d bytes, err %v", len(got), err)
	}
}

func TestGetHTTPStatusError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	c := &Client{HTTP: srv.Client()}
	_, err := c.Get(context.Background(), srv.URL, nil)
	var he *HTTPStatusError
	if !errors.As(err, &he) || he.Code != http.StatusNotFound {
		t.Fatalf("err = %v, want HTTPStatusError 404", err)
	}
}

func TestGetFinalFollowsRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/object/x/" {
			http.Redirect(w, r, "/aanbod/", http.StatusFound)
			return
		}
		w.Write([]byte("overview"))
	}))
	t.Cleanup(srv.Close)
	c := &Client{HTTP: srv.Client()}
	body, final, err := c.GetFinal(context.Background(), srv.URL+"/object/x/", nil)
	if err != nil || string(body) != "overview" || final != srv.URL+"/aanbod/" {
		t.Fatalf("body %q final %q err %v", body, final, err)
	}
}
