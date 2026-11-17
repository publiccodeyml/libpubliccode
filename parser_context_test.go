package publiccode

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// cancelBound is far below the waits the cancelled work would otherwise
// take: one minute for the first blind retry after a 429, 30 seconds for
// the HTTP timeout.
const cancelBound = 10 * time.Second

// cancelOnRequest returns a handler that cancels the test context on the
// first request it gets and then runs next.
func cancelOnRequest(cancel context.CancelFunc, next http.HandlerFunc) http.HandlerFunc {
	var once sync.Once

	return func(w http.ResponseWriter, r *http.Request) {
		once.Do(cancel)
		next(w, r)
	}
}

// waitForClient blocks until the client gives up on the request.
func waitForClient(_ http.ResponseWriter, r *http.Request) {
	<-r.Context().Done()
}

func newNetworkParser(t *testing.T, baseURL string) *Parser {
	t.Helper()

	p, err := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true, BaseURL: baseURL})
	if err != nil {
		t.Fatal(err)
	}

	return p
}

func checkCancelled(t *testing.T, start time.Time, publiccode PublicCode, err error) {
	t.Helper()

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got error %v, want context.Canceled", err)
	}

	if publiccode != nil {
		t.Error("got a PublicCode from a cancelled validation")
	}

	if elapsed := time.Since(start); elapsed > cancelBound {
		t.Errorf("the parser returned %s after the cancellation", elapsed)
	}
}

func TestParseStreamWithContextStopsRateLimitWait(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	// No Retry-After: the client would wait one minute before the next try.
	srv := httptest.NewServer(cancelOnRequest(cancel, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	content := bytes.ReplaceAll(validPubliccode(t), []byte("https://"), []byte(srv.URL+"/"))

	start := time.Now()
	publiccode, err := newNetworkParser(t, srv.URL).ParseStreamWithContext(ctx, bytes.NewReader(content))

	checkCancelled(t, start, publiccode, err)
}

func TestParseWithContextStopsRemoteFetch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	srv := httptest.NewServer(cancelOnRequest(cancel, waitForClient))
	defer srv.Close()

	start := time.Now()
	publiccode, err := newNetworkParser(t, "").ParseWithContext(ctx, srv.URL+"/publiccode.yml")

	checkCancelled(t, start, publiccode, err)
}

// Without a base URL, the parser asks go-vcsurl for the raw root of the
// repository in url. go-vcsurl builds its requests without a context.
func TestParseStreamWithContextStopsRepositoryLookup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	lookup := cancelOnRequest(cancel, waitForClient)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The host probes run to the end, so answer them and stop on the
		// next request.
		if isHostProbe(r) {
			w.WriteHeader(http.StatusNotFound)

			return
		}

		lookup(w, r)
	}))
	defer srv.Close()

	content := bytes.ReplaceAll(validPubliccode(t), []byte("https://"), []byte(srv.URL+"/"))

	start := time.Now()
	publiccode, err := newNetworkParser(t, "").ParseStreamWithContext(ctx, bytes.NewReader(content))

	checkCancelled(t, start, publiccode, err)
}

// go-vcsurl caches which software a host runs, a failed probe included. A
// validation cancelled during the GitLab probe must not make the host look
// like no repository host to the next one.
func TestParseStreamWithContextKeepsHostClassification(t *testing.T) {
	for _, redirect := range []bool{false, true} {
		name := "direct"
		if redirect {
			name = "redirects"
		}

		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			firstDone := make(chan struct{})
			probe := cancelOnRequest(cancel, func(w http.ResponseWriter, r *http.Request) {
				// Answer only after the cancelled validation returned.
				select {
				case <-firstDone:
				case <-r.Context().Done():
					return
				}

				http.SetCookie(w, &http.Cookie{
					Name: "_gitlab_session", Value: "1", Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode,
				})
			})

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if redirect && r.URL.Path == "/api" {
					http.Redirect(w, r, "/signin", http.StatusFound)

					return
				}

				if redirect && r.URL.Path == "/signin" {
					http.Redirect(w, r, "/login", http.StatusFound)

					return
				}

				if (!redirect && r.URL.Path == "/api") || (redirect && r.URL.Path == "/login") {
					probe(w, r)

					return
				}

				w.WriteHeader(http.StatusNotFound)
			}))
			defer srv.Close()

			content := bytes.ReplaceAll(validPubliccode(t), []byte("https://"), []byte(srv.URL+"/"))
			p := newNetworkParser(t, "")

			start := time.Now()
			publiccode, err := p.ParseStreamWithContext(ctx, bytes.NewReader(content))
			close(firstDone)
			checkCancelled(t, start, publiccode, err)

			_, err = p.ParseStreamWithContext(t.Context(), bytes.NewReader(content))

			results, ok := errors.AsType[ValidationResults](err)
			if !ok {
				t.Fatalf("got error %v, want ValidationResults", err)
			}

			for _, res := range results {
				var e ValidationError
				if !errors.As(res, &e) || e.Key != "url" {
					continue
				}

				if strings.Contains(e.Description, "valid code repository") || strings.Contains(e.Description, "raw URL") {
					t.Errorf("the GitLab repository was rejected after a cancelled validation: %s", e.Description)
				}
			}
		})
	}
}

func TestParseStreamWithContextKeepsResultsWhenNotCancelled(t *testing.T) {
	p, err := NewParser(ParserConfig{DisableNetwork: true})
	if err != nil {
		t.Fatal(err)
	}

	publiccode, err := p.ParseStreamWithContext(t.Context(), bytes.NewReader(validPubliccode(t)))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if publiccode == nil {
		t.Fatal("got a nil PublicCode")
	}
}
