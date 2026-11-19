package publiccode

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/publiccodeyml/libpubliccode/v5/internal/httpclient"
)

func TestGetBasicAuth(t *testing.T) {
	d := Domain{BasicAuth: []string{"user:pass"}}
	result := getBasicAuth(d)
	if !strings.HasPrefix(result, "Basic ") {
		t.Errorf("expected 'Basic ' prefix, got %q", result)
	}
}

func TestGetBasicAuthEmpty(t *testing.T) {
	d := Domain{}
	result := getBasicAuth(d)
	if result != "" {
		t.Errorf("expected empty string, got %q", result)
	}
}

func TestIsHostInDomainTrue(t *testing.T) {
	d := Domain{UseTokenFor: []string{"example.com"}}
	if !isHostInDomain(d, "https://example.com/foo") {
		t.Error("expected true")
	}
}

func TestIsHostInDomainPlainHTTP(t *testing.T) {
	d := Domain{UseTokenFor: []string{"example.com"}}
	for _, u := range []string{"http://example.com/foo", "HTTP://example.com/foo", "ftp://example.com/foo"} {
		if isHostInDomain(d, u) {
			t.Errorf("expected false for %s", u)
		}
	}
	if !isHostInDomain(d, "HTTPS://example.com/foo") {
		t.Error("expected true for an upper case https scheme")
	}
}

// TestPlainHTTPGetsNoToken checks that a request to a plain http URL of a
// host in UseTokenFor goes without the token, which would cross the
// network in cleartext.
func TestPlainHTTPGetsNoToken(t *testing.T) {
	var pngBody bytes.Buffer
	if err := png.Encode(&pngBody, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	var auth []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		_, _ = w.Write(pngBody.Bytes())
	}))
	defer srv.Close()

	p, err := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(srv.URL + "/logo.png")
	p.domain = Domain{UseTokenFor: []string{u.Host}, BasicAuth: []string{"user:pass"}}

	if reachable, err := p.isReachable(t.Context(), *u); !reachable || err != nil {
		t.Fatalf("expected reachable, got %v, %v", reachable, err)
	}
	if ok, err := p.validLogo(t.Context(), *u, true); !ok || err != nil {
		t.Fatalf("expected valid logo, got %v, %v", ok, err)
	}
	if len(auth) != 2 || auth[0] != "" || auth[1] != "" {
		t.Errorf("expected two requests without Authorization, got %q", auth)
	}
}

// TestRedirectToPlainHTTPGetsNoToken checks that the token sent to an https
// URL does not follow a redirect to plain http on the same host, which
// net/http would otherwise allow, while an https hop keeps it.
func TestRedirectToPlainHTTPGetsNoToken(t *testing.T) {
	var pngBody bytes.Buffer
	if err := png.Encode(&pngBody, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	var plainAuth []string
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plainAuth = append(plainAuth, r.Header.Get("Authorization"))
		_, _ = w.Write(pngBody.Bytes())
	}))
	defer plain.Close()

	var tlsAuth []string
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tlsAuth = append(tlsAuth, r.Header.Get("Authorization"))
		if r.URL.Path == "/hop.png" {
			http.Redirect(w, r, "/logo.png", http.StatusFound)

			return
		}
		http.Redirect(w, r, plain.URL+"/logo.png", http.StatusFound)
	}))
	defer secure.Close()

	p, err := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true})
	if err != nil {
		t.Fatal(err)
	}
	// The test server certificate is trusted by its own client only, so
	// send through it with the redirect policy of the parser.
	client := secure.Client()
	client.CheckRedirect = p.client.CheckRedirect
	p.httpclient = httpclient.New(client)
	u, _ := url.Parse(secure.URL + "/logo.png")
	p.domain = Domain{UseTokenFor: []string{u.Host}, BasicAuth: []string{"user:pass"}}

	if reachable, err := p.isReachable(t.Context(), *u); !reachable || err != nil {
		t.Fatalf("expected reachable, got %v, %v", reachable, err)
	}
	hop, _ := url.Parse(secure.URL + "/hop.png")
	if ok, err := p.validLogo(t.Context(), *hop, true); !ok || err != nil {
		t.Fatalf("expected valid logo, got %v, %v", ok, err)
	}

	token := "Basic " + base64.StdEncoding.EncodeToString([]byte("user:pass"))
	if len(tlsAuth) != 3 || tlsAuth[0] != token || tlsAuth[1] != token || tlsAuth[2] != token {
		t.Errorf("expected the token on the three https requests, got %q", tlsAuth)
	}
	if len(plainAuth) != 2 || plainAuth[0] != "" || plainAuth[1] != "" {
		t.Errorf("expected two plain http requests without Authorization, got %q", plainAuth)
	}
}

func TestIsHostInDomainFalse(t *testing.T) {
	d := Domain{UseTokenFor: []string{"example.com"}}
	if isHostInDomain(d, "https://other.com/foo") {
		t.Error("expected false")
	}
}

func TestIsHostInDomainEmptyUseTokenFor(t *testing.T) {
	d := Domain{}
	if isHostInDomain(d, "https://example.com") {
		t.Error("expected false for empty UseTokenFor")
	}
}

func TestIsHostInDomainInvalidURL(t *testing.T) {
	d := Domain{UseTokenFor: []string{"example.com"}}
	if isHostInDomain(d, "not-a-url") {
		t.Error("expected false for relative URL with no host")
	}
}

func TestIsHostInDomainMalformedURL(t *testing.T) {
	d := Domain{UseTokenFor: []string{"example.com"}}
	// "%" is a truly malformed URL that causes url.Parse to fail
	if isHostInDomain(d, "%") {
		t.Error("expected false for malformed URL")
	}
}

func TestGetHeaderFromDomainNoMatch(t *testing.T) {
	d := Domain{UseTokenFor: []string{"example.com"}}
	headers := getHeaderFromDomain(d, "https://other.com/foo")
	if headers != nil {
		t.Error("expected nil headers when host not in domain")
	}
}

func TestGetHeaderFromDomainMatch(t *testing.T) {
	d := Domain{UseTokenFor: []string{"example.com"}, BasicAuth: []string{"user:pass"}}
	headers := getHeaderFromDomain(d, "https://example.com/foo")
	if headers == nil {
		t.Fatal("expected non-nil headers")
	}
	if _, ok := headers["Authorization"]; !ok {
		t.Error("expected Authorization header")
	}
}

func TestIsReachableMissingScheme(t *testing.T) {
	p, _ := NewParser(ParserConfig{DisableNetwork: true})
	_, err := p.isReachable(t.Context(), url.URL{Scheme: "", Host: "example.com", Path: "/"})
	if err == nil {
		t.Fatal("expected error for missing scheme")
	}
	if !strings.Contains(err.Error(), "missing URL scheme") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestIsReachableNon200(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer srv.Close()

	p, _ := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true})
	parsed, _ := url.Parse(srv.URL + "/path")
	reachable, err := p.isReachable(t.Context(), *parsed)
	if reachable {
		t.Error("expected not reachable for 404 response")
	}
	if err == nil {
		t.Error("expected error for non-200 response")
	}
}

func TestIsReachableErrorOmitsURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	target := srv.URL + "/path"
	srv.Close()

	p, _ := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true})
	parsed, _ := url.Parse(target)
	reachable, err := p.isReachable(t.Context(), *parsed)
	if reachable || err == nil {
		t.Fatalf("expected an unreachable URL, got %v, %v", reachable, err)
	}
	// The dial error names the address, as the cause, but not the URL.
	if strings.Contains(err.Error(), "/path") {
		t.Errorf("the cause names the URL: %v", err)
	}
}

func TestIsImageFileNamesRequestedURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	p, _ := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true})
	parsed, _ := url.Parse(srv.URL + "/shot.png")
	_, err := p.isImageFile(t.Context(), *parsed, true)

	want := "downloading " + srv.URL + "/shot.png: not found"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

func TestIsImageFileInvalidExtension(t *testing.T) {
	p, _ := NewParser(ParserConfig{DisableNetwork: true})
	u := url.URL{Scheme: "file", Path: "/tmp/test.gif"}
	ok, err := p.isImageFile(t.Context(), u, false)
	if ok {
		t.Error("expected false for .gif extension")
	}
	if err == nil {
		t.Error("expected error for invalid extension")
	}
}

func TestIsImageFileValidExtensionMissing(t *testing.T) {
	p, _ := NewParser(ParserConfig{DisableNetwork: true})
	u := url.URL{Scheme: "file", Path: "/nonexistent/test.png"}
	ok, err := p.isImageFile(t.Context(), u, false)
	if ok {
		t.Error("expected false for nonexistent file")
	}
	if err == nil {
		t.Error("expected error for nonexistent file")
	}
}

func TestValidLogoInvalidExtension(t *testing.T) {
	p, _ := NewParser(ParserConfig{DisableNetwork: true})
	u := url.URL{Scheme: "file", Path: "/tmp/test.gif"}
	ok, err := p.validLogo(t.Context(), u, false)
	if ok {
		t.Error("expected false for .gif extension")
	}
	if err == nil {
		t.Error("expected error for invalid extension")
	}
}

func TestValidLogoMissingFile(t *testing.T) {
	p, _ := NewParser(ParserConfig{DisableNetwork: true})
	u := url.URL{Scheme: "file", Path: "/nonexistent/logo.svg"}
	ok, err := p.validLogo(t.Context(), u, false)
	if ok {
		t.Error("expected false for nonexistent file")
	}
	if err == nil {
		t.Error("expected error for nonexistent file")
	}
}

func TestValidLogoRemoteNoNetwork(t *testing.T) {
	// Remote URL but network disabled: validLogo returns true for svg without downloading.
	p, _ := NewParser(ParserConfig{DisableNetwork: true})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	parsed, _ := url.Parse(srv.URL + "/logo.svg")
	// network=false: fileExists returns true for non-file scheme, and validLogo skips download
	ok, err := p.validLogo(t.Context(), *parsed, false)
	if !ok {
		t.Errorf("expected true for remote SVG with network=false (no download): %v", err)
	}
}

func TestValidLogoRemoteDownloadFailure(t *testing.T) {
	// Remote PNG URL that is reachable (200) but returns non-PNG data.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "logo.png") {
			// Return 200 but with invalid PNG content
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("not a valid PNG file at all"))
		} else {
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	p, _ := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true})
	parsed, _ := url.Parse(srv.URL + "/logo.png")
	ok, err := p.validLogo(t.Context(), *parsed, true)
	// The downloaded file is not a valid PNG, so DecodeConfig should fail.
	if ok {
		t.Error("expected false for invalid PNG content")
	}
	if err == nil {
		t.Error("expected error for invalid PNG content")
	}
}

func TestIsReachableSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	p, _ := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true})
	parsed, _ := url.Parse(srv.URL + "/path")
	reachable, err := p.isReachable(t.Context(), *parsed)
	if !reachable {
		t.Errorf("expected reachable for 200 response, got err: %v", err)
	}
}

func TestValidLogoRemoteSingleFetch(t *testing.T) {
	var pngBody bytes.Buffer
	if err := png.Encode(&pngBody, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		body      string
		status    int
		wantError string
	}{
		{name: "logo.svg", body: "<svg/>"},
		{name: "logo.svgz", body: "compressed SVG"},
		{name: "logo.jpg", body: "JPEG"},
		{name: "logo.jpeg", body: "JPEG"},
		{name: "logo.webp", body: "WebP"},
		{name: "logo.avif", body: "AVIF"},
		{name: "logo.png", body: pngBody.String()},
		{name: "invalid.png", body: "invalid PNG", wantError: "image: unknown format"},
		{name: "missing.svg", status: http.StatusInternalServerError, wantError: "unexpected status 500"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			t.Setenv("TMPDIR", tmp)
			requests := 0
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.Header.Get("Authorization") != "Basic dXNlcjpwYXNz" {
					t.Error("missing configured authorization")
				}
				if requests > 1 {
					w.WriteHeader(http.StatusInternalServerError)

					return
				}
				if tc.status != 0 {
					w.WriteHeader(tc.status)
				}
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			p, err := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true})
			if err != nil {
				t.Fatal(err)
			}
			u, _ := url.Parse(srv.URL + "/" + tc.name)
			p.domain = Domain{UseTokenFor: []string{u.Host}, BasicAuth: []string{"user:pass"}}
			p.httpclient = httpclient.New(srv.Client())
			ok, err := p.validLogo(t.Context(), *u, true)
			if tc.wantError == "" {
				if !ok || err != nil {
					t.Fatalf("expected valid logo, got %v, %v", ok, err)
				}
			} else if ok || err == nil || !strings.Contains(err.Error(), tc.wantError) {
				t.Fatalf("expected %q, got %v, %v", tc.wantError, ok, err)
			}
			if tc.status != 0 && strings.Count(err.Error(), "downloading ") != 1 {
				t.Errorf("expected one downloading prefix: %v", err)
			}
			if requests != 1 {
				t.Errorf("expected one request, got %d", requests)
			}
			entries, err := os.ReadDir(tmp)
			if err != nil || len(entries) != 0 {
				t.Errorf("temporary directory is not empty: %v, %v", entries, err)
			}
		})
	}
}

func TestValidLogoLocalPNG(t *testing.T) {
	p, err := NewParser(ParserConfig{DisableNetwork: true})
	if err != nil {
		t.Fatal(err)
	}
	filename := filepath.Join(t.TempDir(), "logo.png")
	var body bytes.Buffer
	if err := png.Encode(&body, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	for _, content := range [][]byte{body.Bytes(), []byte("invalid PNG")} {
		if err := os.WriteFile(filename, content, 0o600); err != nil {
			t.Fatal(err)
		}
		ok, err := p.validLogo(t.Context(), url.URL{Scheme: "file", Path: filename}, false)
		wantValid := bytes.Equal(content, body.Bytes())
		if ok != wantValid || (err == nil) != wantValid {
			t.Errorf("expected valid=%v, got %v, %v", wantValid, ok, err)
		}
	}
}

func TestMatchesOembedSchemeHostWildcard(t *testing.T) {
	tests := []struct {
		link string
		want bool
	}{
		{"https://www.youtube.com/watch?v=x", true},
		{"https://m.youtube.com/watch?v=x", true},
		{"https://news.curated.co/issues/1", true},
		{"https://farm1.static.flickr.com/a/b", true},
		{"https://evil.example/?u=https://www.youtube.com/watch?v=x", false},
		{"https://evil.example/x.youtube.com/watch?v=x", false},
		{"https://evil.example/x.curated.co/a", false},
		{"https://evil.example?.youtube.com/watch", false},
		{"https://evil.example#.youtube.com/watch", false},
	}

	for _, tt := range tests {
		if got := matchesOembedScheme(tt.link); got != tt.want {
			t.Errorf("matchesOembedScheme(%q) = %v, want %v", tt.link, got, tt.want)
		}
	}
}
