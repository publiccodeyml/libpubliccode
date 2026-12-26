package publiccode

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestIsRepoRecognizesMercurialOverHTTP(t *testing.T) {
	tests := []struct {
		name        string
		contentType string
		status      int
		want        bool
	}{
		{"Mercurial", "application/mercurial-0.1", http.StatusOK, true},
		{"Mercurial with a media type parameter", "application/mercurial-0.1; charset=utf-8", http.StatusOK, true},
		{"ordinary web page", "text/html", http.StatusOK, false},
		{"failed Mercurial request", "application/mercurial-0.1", http.StatusNotFound, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/hg/project/" || r.URL.Query().Get("cmd") != "capabilities" {
					http.NotFound(w, r)

					return
				}
				if r.Method != http.MethodGet || r.URL.Query().Get("tenant") != "example" {
					t.Errorf("unexpected capabilities request: %s %s", r.Method, r.URL)
				}
				w.Header().Set("Content-Type", tt.contentType)
				w.WriteHeader(tt.status)
			}))
			defer server.Close()

			p, err := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true})
			if err != nil {
				t.Fatal(err)
			}
			u, err := url.Parse(server.URL + "/hg/project/?tenant=example")
			if err != nil {
				t.Fatal(err)
			}
			if got := p.isRepo(t.Context(), u); got != tt.want {
				t.Errorf("isRepo = %t, want %t", got, tt.want)
			}
			if got := u.RawQuery; got != "tenant=example" {
				t.Errorf("isRepo changed the repository URL query to %q", got)
			}
		})
	}
}

func TestParserNetworkPolicyIsolation(t *testing.T) {
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL + "/org/repo")
	if err != nil {
		t.Fatal(err)
	}
	strict, err := NewParser(ParserConfig{})
	if err != nil {
		t.Fatal(err)
	}
	permissive, err := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true})
	if err != nil {
		t.Fatal(err)
	}
	base := &url.URL{Scheme: "file", Path: t.TempDir()}
	for _, validate := range []func() error{
		func() error {
			return validateFieldsV0(t.Context(), &PublicCodeV0{URL: (*URL)(u)}, strict, nil, true, base)
		},
		func() error {
			return validateFieldsV1(t.Context(), &PublicCodeV1{URL: (*URL)(u)}, strict, nil, true, base)
		},
	} {
		err := validate()
		if err == nil || !strings.Contains(err.Error(), "is not a valid code repository") {
			t.Fatalf("expected repository rejection, got %v", err)
		}
	}
	_, _ = strict.getRawRoot(t.Context(), u)
	_ = strict.toAbsoluteURL(t.Context(), srv.URL+"/org/repo/blob/main/logo.svg", base, true)
	if got := requests.Load(); got != 0 {
		t.Fatalf("strict parser sent %d private requests", got)
	}
	// Create a parser without AllowNetworkToPrivateHosts after the permissive
	// one. If NewParser changed the client shared by all parsers, the
	// permissive parser would no longer reach the local test server.
	if _, err := NewParser(ParserConfig{}); err != nil {
		t.Fatal(err)
	}
	if !permissive.isRepo(t.Context(), u) {
		t.Fatal("permissive parser rejected local repository")
	}
	if requests.Load() == 0 {
		t.Fatal("permissive parser did not reach server")
	}
}

func TestConcurrentParserNetworkPolicies(t *testing.T) {
	var unexpected atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.UserAgent() != "permissive-parser" {
			unexpected.Add(1)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL + "/org/repo")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, allow := range []bool{false, true} {
		wg.Go(func() {
			for range 10 {
				agent := "strict-parser"
				if allow {
					agent = "permissive-parser"
				}
				p, err := NewParser(ParserConfig{AllowNetworkToPrivateHosts: allow, UserAgent: agent})
				if err != nil {
					t.Error(err)

					return
				}
				if got := p.isRepo(t.Context(), u); got != allow {
					t.Errorf("isRepo = %v, allow private = %v", got, allow)
				}
				_, _ = p.getRawRoot(t.Context(), u)
				_ = p.getRawFile(t.Context(), u)
			}
		})
	}
	wg.Wait()
	if got := unexpected.Load(); got != 0 {
		t.Fatalf("got %d requests with unexpected User-Agent", got)
	}
}

// Publishers write the url key with a trailing slash or a ".git" suffix. Both
// must give the same raw root as the plain repository URL.
func TestGetRawRootTrimsRepositoryURL(t *testing.T) {
	p, err := NewParser(ParserConfig{Branch: "main"})
	if err != nil {
		t.Fatal(err)
	}

	p.client.Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected request: %s", r.URL)

		return nil, http.ErrNotSupported
	})

	tests := []struct {
		url  string
		want string
	}{
		{"https://github.com/owner/repo", "https://raw.githubusercontent.com/owner/repo/main/"},
		{"https://github.com/owner/repo/", "https://raw.githubusercontent.com/owner/repo/main/"},
		{"https://github.com/owner/repo.git/", "https://raw.githubusercontent.com/owner/repo/main/"},
		{"https://gitlab.com/owner/repo.git", "https://gitlab.com/owner/repo/-/raw/main/"},
		{"https://gitlab.com/group/sub/repo/", "https://gitlab.com/group/sub/repo/-/raw/main/"},
		{"https://gitlab.com/owner/repo.git/", "https://gitlab.com/owner/repo/-/raw/main/"},
		{"https://bitbucket.org/owner/repo.git", "https://bitbucket.org/owner/repo/raw/main/"},
		{"https://bitbucket.org/owner/repo/", "https://bitbucket.org/owner/repo/raw/main/"},
	}

	for _, tt := range tests {
		u, err := url.Parse(tt.url)
		if err != nil {
			t.Fatal(err)
		}

		root, err := p.getRawRoot(t.Context(), u)
		if err != nil {
			t.Errorf("getRawRoot(%s): %v", tt.url, err)

			continue
		}

		if got := root.String(); got != tt.want {
			t.Errorf("getRawRoot(%s) = %s, want %s", tt.url, got, tt.want)
		}
	}
}

func TestGetRawRootUsesConfiguredBranch(t *testing.T) {
	p, err := NewParser(ParserConfig{Branch: "release-1.2"})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse("https://github.com/example/project")
	if err != nil {
		t.Fatal(err)
	}
	root, err := p.getRawRoot(t.Context(), u)
	if err != nil {
		t.Fatal(err)
	}
	want := "https://raw.githubusercontent.com/example/project/release-1.2/"
	if got := root.String(); got != want {
		t.Fatalf("raw root = %q, want %q", got, want)
	}
}
