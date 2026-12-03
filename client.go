// Package satsio is a client for the Satsio external trading API
// (/api/v1/ext). Public market data needs no key; every other call is signed
// with an API key and secret.
package satsio

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const (
	basePath      = "/ext" // under the API root, e.g. https://api.satsio.com/api/v1
	maxRecvWindow = 60 * time.Second
)

// ErrNoAPIKey is returned by a signed call on a client made without WithAPIKey.
var ErrNoAPIKey = errors.New("satsio: this call needs an API key; use WithAPIKey")

// Client calls the external API. It is safe for concurrent use.
type Client struct {
	baseURL    string // scheme and host, plus any path prefix; no trailing slash
	key        string
	secret     string
	http       *http.Client
	signedHTTP *http.Client  // http, but refusing redirects: for signed requests
	recvWindow time.Duration // 0 means the server default (5 s)
	header     http.Header   // extra headers for every request, from WithHeader
	offsetMs   atomic.Int64  // server clock minus local clock, set by SyncTime
	now        func() time.Time
}

// Option configures a Client.
type Option func(*Client)

// WithAPIKey sets the key and secret used to sign private calls.
func WithAPIKey(key, secret string) Option {
	return func(c *Client) { c.key, c.secret = key, secret }
}

// WithHTTPClient replaces http.DefaultClient. Avoid a client with a
// Timeout if you use streams; use the context instead.
func WithHTTPClient(h *http.Client) Option {
	return func(c *Client) { c.http = h }
}

// WithHeader adds a header to every request. It cannot replace the signing
// headers.
func WithHeader(name, value string) Option {
	return func(c *Client) {
		if c.header == nil {
			c.header = http.Header{}
		}
		c.header.Add(name, value)
	}
}

// WithRecvWindow sets how old a signed request may be when it reaches the
// server (X-RECV-WINDOW). The server default is 5 s; the maximum is 60 s.
func WithRecvWindow(d time.Duration) Option {
	return func(c *Client) { c.recvWindow = d }
}

// DefaultURL is the Satsio API root to pass to New.
const DefaultURL = "https://api.satsio.com/api/v1"

// New returns a client for the API root baseURL, normally DefaultURL. The
// client calls the external API under it, at baseURL + "/ext".
func New(baseURL string, opts ...Option) (*Client, error) {
	u, err := url.Parse(baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("satsio: base URL must be like %s, got %q", DefaultURL, baseURL)
	}
	c := &Client{baseURL: strings.TrimRight(baseURL, "/"), http: http.DefaultClient, now: time.Now}
	for _, o := range opts {
		o(c)
	}
	if c.recvWindow != 0 && (c.recvWindow < time.Millisecond || c.recvWindow > maxRecvWindow) {
		return nil, fmt.Errorf("satsio: recv window must be 1ms..60s, got %s", c.recvWindow)
	}
	if (c.key == "") != (c.secret == "") {
		return nil, errors.New("satsio: API key and secret must both be set")
	}
	if c.http == nil {
		c.http = http.DefaultClient
	}
	// A signed request is not followed to another URL: its signing headers
	// would go along, and its signature only fits the URL it was made for.
	// A copy shares the original's transport and its connections.
	signed := *c.http
	signed.CheckRedirect = func(req *http.Request, _ []*http.Request) error {
		return &redirectError{status: req.Response.StatusCode, host: req.URL.Host}
	}
	c.signedHTTP = &signed
	return c, nil
}

// redirectError stops a signed request at a redirect.
type redirectError struct {
	status int
	host   string
}

func (e *redirectError) Error() string {
	return fmt.Sprintf("unexpected redirect (HTTP %d) to %s", e.status, e.host)
}

// SyncTime reads the server clock (GET /time) and corrects the timestamps of
// later signed requests by the difference. Call it at start-up, and again if
// calls fail with CodeTimestampInvalid.
func (c *Client) SyncTime(ctx context.Context) error {
	start := c.now()
	server, err := c.ServerTime(ctx)
	if err != nil {
		return err
	}
	end := c.now()
	// Assume the server read its clock halfway through the round trip.
	local := start.UnixMilli() + (end.UnixMilli()-start.UnixMilli())/2
	c.offsetMs.Store(server.UnixMilli() - local)
	return nil
}

// do sends one request to the external API (basePath+path) and decodes a 2xx JSON body into out
// (if out is not nil). body, if not nil, is sent as JSON. signed adds the
// API-key headers.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, signed bool, out any) error {
	path = basePath + path
	resp, err := c.send(ctx, method, path, query, body, signed)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("satsio: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return newAPIError(resp, data)
	}
	if out == nil || len(data) == 0 {
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		if bytes.HasPrefix(bytes.TrimSpace(data), []byte("<")) {
			return htmlError(method, path, resp)
		}
		return fmt.Errorf("satsio: decode %s %s: %w", method, path, err)
	}
	return nil
}

// htmlError reports an HTML page where JSON was expected, e.g. from a wrong
// base URL.
func htmlError(method, path string, resp *http.Response) error {
	return fmt.Errorf("satsio: %s %s: got an HTML page, not JSON (HTTP %d from %s); check the base URL",
		method, path, resp.StatusCode, resp.Request.URL.Host)
}

// send builds, signs and sends a request to path under the API root (e.g.
// "/ext/time" or "/ext/stream/depth") and returns the raw response, which the
// caller must close. Streams use it directly.
func (c *Client) send(ctx context.Context, method, path string, query url.Values, body any, signed bool) (*http.Response, error) {
	if signed && c.key == "" {
		return nil, ErrNoAPIKey
	}
	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	// Marshal once: the signed bytes must be the sent bytes.
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			return nil, fmt.Errorf("satsio: encode body: %w", err)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("satsio: build request: %w", err)
	}
	for k, v := range c.header {
		req.Header[k] = v
	}
	req.Header.Set("Accept", "application/json")
	if raw != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if signed {
		ts := strconv.FormatInt(c.now().UnixMilli()+c.offsetMs.Load(), 10)
		req.Header.Set("X-API-KEY", c.key)
		req.Header.Set("X-TIMESTAMP", ts)
		// RequestURI is exactly what net/http writes on the request line.
		req.Header.Set("X-SIGNATURE", Sign(c.secret, ts, method, req.URL.RequestURI(), raw))
		if c.recvWindow > 0 {
			req.Header.Set("X-RECV-WINDOW", strconv.FormatInt(c.recvWindow.Milliseconds(), 10))
		}
	}
	hc := c.http
	if signed {
		hc = c.signedHTTP
	}
	resp, err := hc.Do(req)
	if err != nil {
		var re *redirectError
		if errors.As(err, &re) {
			return nil, fmt.Errorf("satsio: %s %s: %w", method, path, re)
		}
		return nil, fmt.Errorf("satsio: %s %s: %w", method, path, err)
	}
	return resp, nil
}
