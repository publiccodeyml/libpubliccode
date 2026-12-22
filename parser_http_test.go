package publiccode

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func newPrivateNetworkParser(t *testing.T) *Parser {
	t.Helper()

	p, err := NewParser(ParserConfig{DisableNetwork: true, AllowNetworkToPrivateHosts: true})
	if err != nil {
		t.Fatal(err)
	}

	return p
}

func validPubliccode(t *testing.T) []byte {
	t.Helper()

	content, err := os.ReadFile("testdata/v0/valid/valid.yml")
	if err != nil {
		t.Fatal(err)
	}

	return content
}

func TestParseRejectsFailedHTTPResponses(t *testing.T) {
	content := validPubliccode(t)

	for _, tc := range []struct {
		status int
		want   string
	}{
		{http.StatusNotFound, "404 Not Found"},
		{http.StatusInternalServerError, "500 Internal Server Error"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write(content)
			}))
			defer srv.Close()

			uri := srv.URL + "/publiccode.yml"

			_, err := newPrivateNetworkParser(t).Parse(uri)
			if err == nil {
				t.Fatal("expected an error for a failed download")
			}

			if !strings.Contains(err.Error(), uri) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not name %s and %s", err, uri, tc.want)
			}
		})
	}
}

func TestParseHTTPSuccess(t *testing.T) {
	content := validPubliccode(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(content)
	}))
	defer srv.Close()

	if _, err := newPrivateNetworkParser(t).Parse(srv.URL + "/publiccode.yml"); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestParseHTTPRedirect(t *testing.T) {
	content := validPubliccode(t)

	mux := http.NewServeMux()
	mux.HandleFunc("/old.yml", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/publiccode.yml", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/gone.yml", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/missing.yml", http.StatusFound)
	})
	mux.HandleFunc("/publiccode.yml", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(content)
	})
	mux.HandleFunc("/missing.yml", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write(content)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	p := newPrivateNetworkParser(t)

	if _, err := p.Parse(srv.URL + "/old.yml"); err != nil {
		t.Errorf("redirect to a valid file: unexpected error: %v", err)
	}

	_, err := p.Parse(srv.URL + "/gone.yml")
	if err == nil || !strings.Contains(err.Error(), "404 Not Found") {
		t.Errorf("redirect to a missing file: got %v, want a 404 error", err)
	}
}

type closeTracker struct {
	io.Reader

	closed bool
}

func (c *closeTracker) Close() error {
	c.closed = true

	return nil
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestParseHTTPClosesBody(t *testing.T) {
	content := validPubliccode(t)

	for _, status := range []int{http.StatusOK, http.StatusNotFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			body := &closeTracker{Reader: strings.NewReader(string(content))}

			p := newPrivateNetworkParser(t)
			p.client = &http.Client{Transport: roundTripperFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: status,
					Status:     http.StatusText(status),
					Body:       body,
					Request:    r,
				}, nil
			})}

			_, _ = p.Parse("https://example.org/publiccode.yml")

			if !body.closed {
				t.Error("response body was not closed")
			}
		})
	}
}

func TestParseHTTPRedirectResolvesRelativeFilesFromTarget(t *testing.T) {
	content, err := os.ReadFile("testdata/v0/valid/valid.minimal.v0.8.yml")
	if err != nil {
		t.Fatal(err)
	}

	logo, err := os.ReadFile("testdata/v0/valid/assets/img/logo.png")
	if err != nil {
		t.Fatal(err)
	}

	var (
		oldLogoRequests atomic.Int32
		srv             *httptest.Server
	)

	mux := http.NewServeMux()
	mux.HandleFunc("/old/publiccode.yml", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/new/publiccode.yml", http.StatusMovedPermanently)
	})
	mux.HandleFunc("/new/publiccode.yml", func(w http.ResponseWriter, _ *http.Request) {
		// Point the repository at this server, so that no check leaves it.
		file := strings.Replace(string(content),
			"https://github.com/italia/developers.italia.it.git", srv.URL+"/repo.git", 1)
		_, _ = w.Write([]byte(file + "logo: logo.png\n"))
	})
	mux.HandleFunc("/new/logo.png", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(logo)
	})
	mux.HandleFunc("/old/logo.png", func(w http.ResponseWriter, _ *http.Request) {
		oldLogoRequests.Add(1)
		w.WriteHeader(http.StatusNotFound)
	})

	srv = httptest.NewServer(mux)
	defer srv.Close()

	p, err := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true})
	if err != nil {
		t.Fatal(err)
	}

	_, err = p.Parse(srv.URL + "/old/publiccode.yml")

	var results ValidationResults
	if err != nil && !errors.As(err, &results) {
		t.Fatalf("unexpected error: %v", err)
	}

	for _, r := range results {
		var e ValidationError
		if errors.As(r, &e) && e.Key == "logo" {
			t.Errorf("unexpected logo error: %s", e.Description)
		}
	}

	if n := oldLogoRequests.Load(); n != 0 {
		t.Errorf("logo fetched %d times beside the redirecting address", n)
	}
}

func TestParseHTTPResolvesRelativeFilesFromServedAddress(t *testing.T) {
	content, err := os.ReadFile("testdata/v0/valid/valid.minimal.v0.8.yml")
	if err != nil {
		t.Fatal(err)
	}

	logo, err := os.ReadFile("testdata/v0/valid/assets/img/logo.png")
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name     string
		ymlPath  string
		logoPath string
		start    func(srvURL string) string
		query    string
		redirect bool
		auth     bool
		// forceQuery is set when the address ends with an empty query.
		forceQuery bool
	}{
		{
			name:     "redirect to the host root",
			ymlPath:  "/{$}",
			logoPath: "/logo.png",
			start:    func(srvURL string) string { return srvURL + "/old/publiccode.yml" },
			redirect: true,
		},
		{
			name:     "credentials in the address",
			ymlPath:  "/files/publiccode.yml",
			logoPath: "/files/logo.png",
			start: func(srvURL string) string {
				return strings.Replace(srvURL, "http://", "http://user:pass@", 1) + "/files/publiccode.yml"
			},
			auth: true,
		},
		{
			name:     "query in the address",
			ymlPath:  "/files/publiccode.yml",
			logoPath: "/files/logo.png",
			start:    func(srvURL string) string { return srvURL + "/files/publiccode.yml?at=release" },
			query:    "at=release",
		},
		{
			name:       "empty query in the address",
			ymlPath:    "/files/publiccode.yml",
			logoPath:   "/files/logo.png",
			start:      func(srvURL string) string { return srvURL + "/files/publiccode.yml?" },
			forceQuery: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var srv *httptest.Server

			mux := http.NewServeMux()
			if tt.redirect {
				mux.HandleFunc("/old/publiccode.yml", func(w http.ResponseWriter, _ *http.Request) {
					// An absolute address with no path at all.
					w.Header().Set("Location", srv.URL)
					w.WriteHeader(http.StatusFound)
				})
			}

			mux.HandleFunc(tt.ymlPath, func(w http.ResponseWriter, _ *http.Request) {
				// Point the repository at this server, so that no check leaves it.
				file := strings.Replace(string(content),
					"https://github.com/italia/developers.italia.it.git", srv.URL+"/repo.git", 1)
				_, _ = w.Write([]byte(file + "logo: logo.png\n"))
			})
			mux.HandleFunc(tt.logoPath, func(w http.ResponseWriter, r *http.Request) {
				if user, pass, _ := r.BasicAuth(); tt.auth && (user != "user" || pass != "pass") {
					w.WriteHeader(http.StatusUnauthorized)

					return
				}

				if r.URL.RawQuery != tt.query || strings.HasSuffix(r.RequestURI, "?") != tt.forceQuery {
					w.WriteHeader(http.StatusNotFound)

					return
				}

				_, _ = w.Write(logo)
			})

			srv = httptest.NewServer(mux)
			defer srv.Close()

			p, err := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true})
			if err != nil {
				t.Fatal(err)
			}

			_, err = p.Parse(tt.start(srv.URL))

			var results ValidationResults
			if err != nil && !errors.As(err, &results) {
				t.Fatalf("unexpected error: %v", err)
			}

			for _, r := range results {
				var e ValidationError
				if errors.As(r, &e) && e.Key == "logo" {
					t.Errorf("unexpected logo error: %s", e.Description)
				}
			}
		})
	}
}
