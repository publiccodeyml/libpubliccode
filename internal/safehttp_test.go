package netutil

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestIsPublicIP(t *testing.T) {
	cases := map[string]bool{
		"8.8.8.8":           true,
		"1.1.1.1":           true,
		"93.184.216.34":     true,
		"127.0.0.1":         false, // loopback
		"10.0.0.1":          false, // private
		"192.168.1.1":       false, // private
		"172.16.0.1":        false, // private
		"169.254.169.254":   false, // link-local (cloud metadata)
		"100.64.0.1":        false, // CGNAT
		"100.127.255.255":   false, // CGNAT, last address
		"100.63.255.255":    true,  // just below CGNAT
		"100.128.0.1":       true,  // just above CGNAT
		"224.0.0.1":         false, // multicast
		"239.255.255.250":   false, // multicast (SSDP)
		"0.0.0.0":           false, // unspecified
		"::1":               false, // IPv6 loopback
		"fc00::1":           false, // IPv6 ULA
		"fe80::1":           false, // IPv6 link-local
		"ff01::1":           false, // IPv6 interface-local multicast
		"ff02::1":           false, // IPv6 link-local multicast
		"ff0e::1":           false, // IPv6 global multicast
		"::ffff:127.0.0.1":  false, // IPv4-mapped loopback
		"::ffff:10.0.0.1":   false, // IPv4-mapped private
		"::ffff:100.64.0.1": false, // IPv4-mapped CGNAT
		"::ffff:8.8.8.8":    true,  // IPv4-mapped public
	}

	for addr, want := range cases {
		got := isPublicIP(net.ParseIP(addr))
		if got != want {
			t.Errorf("isPublicIP(%s) = %v, want %v", addr, got, want)
		}
	}
}

// TestSafeHTTPClientBlocksPrivate proves the default (allowPrivate=false) client
// refuses to connect to a loopback address, defeating SSRF, while the opt-out
// client can reach it.
func TestSafeHTTPClientBlocksPrivate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	blocked := SafeHTTPClient(5*time.Second, false)
	if _, err := getBody(t.Context(), blocked, srv.URL); err == nil {
		t.Fatal("expected the SSRF guard to block the loopback request")
	} else if !errors.Is(err, ErrBlockedAddress) && !strings.Contains(err.Error(), "non-public") {
		t.Errorf("expected a blocked-address error, got: %v", err)
	}

	allowed := SafeHTTPClient(5*time.Second, true)
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	resp, err := allowed.Do(req)
	if err != nil {
		t.Fatalf("expected the opt-out client to reach the server, got: %v", err)
	}
	_ = resp.Body.Close()
}

// TestClientsShareConnections checks that clients built for different
// parsers reuse one pooled connection per server, and that a client which
// blocks private addresses never reuses one opened by a client that allows
// them.
func TestClientsShareConnections(t *testing.T) {
	var conns atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ok")
	}))
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			conns.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()

	for i := range 10 {
		client := SafeHTTPClient(time.Duration(i+1)*time.Second, true, WithUserAgent(fmt.Sprintf("agent-%d", i)))
		if _, err := getBody(t.Context(), client, srv.URL); err != nil {
			t.Fatalf("client %d: %v", i, err)
		}
	}
	if got := conns.Load(); got != 1 {
		t.Errorf("10 clients opened %d connections, want 1", got)
	}

	blocked := SafeHTTPClient(5*time.Second, false)
	if _, err := getBody(t.Context(), blocked, srv.URL); !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("blocking client reached a pooled private connection: %v", err)
	}
}

// roundTripFunc lets us stub a RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newResponse(body string, contentLength int64) *http.Response {
	return &http.Response{
		StatusCode:    http.StatusOK,
		Body:          io.NopCloser(strings.NewReader(body)),
		ContentLength: contentLength,
		Header:        make(http.Header),
	}
}

func TestResponseSizeLimitOnRead(t *testing.T) {
	// Unknown Content-Length, body larger than max: the limit must trigger while
	// reading the body.
	transport := &safeTransport{
		base: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return newResponse(strings.Repeat("A", 100), -1), nil
		}),
		max: 10,
	}

	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com", nil)
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("unexpected transport error: %v", err)
	}

	defer resp.Body.Close()
	_, err = io.ReadAll(resp.Body)
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Errorf("expected ErrResponseTooLarge while reading, got: %v", err)
	}
}

// closeRecorder records whether the transport closed the body it got.
type closeRecorder struct {
	io.Reader

	closed bool
}

func (c *closeRecorder) Close() error {
	c.closed = true

	return nil
}

func TestResponseSizeLimitOnContentLength(t *testing.T) {
	// An advertised Content-Length over the limit drops the body up front
	// and fails the first read, but keeps the status readable.
	body := &closeRecorder{Reader: strings.NewReader("small")}
	transport := &safeTransport{
		base: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			resp := newResponse("", 1000)
			resp.Body = body

			return resp, nil
		}),
		max: 10,
	}

	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com", nil)
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("unexpected transport error: %v", err)
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
	if !body.closed {
		t.Error("the over-limit body was not closed")
	}

	_, err = io.ReadAll(resp.Body)
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Errorf("expected ErrResponseTooLarge while reading, got: %v", err)
	}
}

func TestResponseUnderLimitIsReadFully(t *testing.T) {
	const body = "within limit"
	transport := &safeTransport{
		base: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return newResponse(body, int64(len(body))), nil
		}),
		max: MaxResponseBytes,
	}

	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com", nil)
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("unexpected read error: %v", err)
	}
	if string(got) != body {
		t.Errorf("body mismatch: got %q, want %q", got, body)
	}
}

func TestUserAgentTransportSetsTheDefault(t *testing.T) {
	const userAgent = "libpubliccode/1.2.3 (+https://example.org)"

	var got string
	transport := &userAgentTransport{
		base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			got = r.Header.Get("User-Agent")

			return newResponse("", 0), nil
		}),
		userAgent: userAgent,
	}

	req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com", nil)
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	defer resp.Body.Close()

	if got != userAgent {
		t.Errorf("User-Agent sent: got %q, want %q", got, userAgent)
	}

	// A RoundTripper must not modify the request it is handed.
	if _, set := req.Header["User-Agent"]; set {
		t.Errorf("the original request was modified: %q", req.Header.Get("User-Agent"))
	}
}

func TestUserAgentTransportKeepsTheCallerHeader(t *testing.T) {
	cases := map[string]string{
		"caller sets its own": "harvester/2.0",
		"caller clears it":    "",
	}

	for name, want := range cases {
		t.Run(name, func(t *testing.T) {
			var got string
			var seen bool

			transport := &userAgentTransport{
				base: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					got, seen = r.Header.Get("User-Agent"), true

					return newResponse("", 0), nil
				}),
				userAgent: "libpubliccode/1.2.3",
			}

			req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://example.com", nil)
			req.Header["User-Agent"] = []string{want}

			resp, err := transport.RoundTrip(req)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			defer resp.Body.Close()

			if !seen {
				t.Fatal("the base transport was not called")
			}
			if got != want {
				t.Errorf("User-Agent sent: got %q, want %q", got, want)
			}
		})
	}
}

// TestSafeHTTPClientSendsUserAgent checks the User-Agent all the way down to the
// wire, and that the library's own is sent when none is given.
func TestSafeHTTPClientSendsUserAgent(t *testing.T) {
	const userAgent = "libpubliccode/1.2.3 (+https://example.org)"

	// The server echoes back what it received, so there is nothing shared
	// between the handler and the test.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, r.UserAgent()) //nolint:gosec // This local test server echoes a header as plain text.
	}))
	defer srv.Close()

	got, err := getBody(t.Context(), SafeHTTPClient(5*time.Second, true, WithUserAgent(userAgent)), srv.URL)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != userAgent {
		t.Errorf("User-Agent received by the server: got %q, want %q", got, userAgent)
	}

	if got, err = getBody(t.Context(), SafeHTTPClient(5*time.Second, true), srv.URL); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != UserAgent() {
		t.Errorf("User-Agent received by the server: got %q, want the default %q", got, UserAgent())
	}
}

// getBody GETs url and returns the response body as a string.
func getBody(ctx context.Context, client *http.Client, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", fmt.Errorf("create request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("get body: %w", err)
	}

	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)

	return string(body), err
}

func TestCheckRedirect(t *testing.T) {
	for _, tc := range []struct {
		url      string
		hops     int
		wantAuth bool
		wantErr  bool
	}{
		{url: "https://example.com/a", hops: 1, wantAuth: true},
		{url: "http://example.com/a", hops: 1},
		{url: "https://example.com/a", hops: maxRedirects, wantAuth: true, wantErr: true},
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, tc.url, nil)
		req.Header.Set("Authorization", "Basic dXNlcjpwYXNz")
		err := checkRedirect(req, make([]*http.Request, tc.hops))
		if (err != nil) != tc.wantErr {
			t.Errorf("%s after %d hops: error %v, want error %v", tc.url, tc.hops, err, tc.wantErr)
		}
		if got := req.Header.Get("Authorization") != ""; got != tc.wantAuth && !tc.wantErr {
			t.Errorf("%s: Authorization kept %v, want %v", tc.url, got, tc.wantAuth)
		}
	}
}
