package publiccode

import (
	"context"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/alranel/go-vcsurl/v2"
)

// go-vcsurl sends every request with the HTTP client stored in its package
// variable vcsurl.Client, shared by all parsers. vcsurlSlot lets only one
// parser at a time set that variable and call go-vcsurl. It is a channel so
// that a parser waiting for its turn stops when its context ends.
var vcsurlSlot = make(chan struct{}, 1)

// callVCS runs call with vcsurl.Client set to this parser's HTTP client, so
// go-vcsurl requests use the parser's settings for private addresses,
// timeout and User-Agent. The previous client is put back afterwards, so
// code outside this library that sets vcsurl.Client keeps its own value.
//
// go-vcsurl caches per host whether it runs GitLab, Gitea or Forgejo, and an
// interrupted probe would record the host as none of them for the life of
// the process. So when ctx ends, callVCS returns at once but call goes on in
// the background: the transport lets the probes finish within the client
// timeout and stops the other requests. The caller must not read what call
// writes unless callVCS returns nil.
func (p *Parser) callVCS(ctx context.Context, call func()) error {
	select {
	case vcsurlSlot <- struct{}{}:
	case <-ctx.Done():
		return fmt.Errorf("waiting for the repository lookup: %w", ctx.Err())
	}

	base := p.client.Transport
	if base == nil {
		base = http.DefaultTransport
	}

	client := *p.client
	client.Transport = &contextTransport{ctx: ctx, base: base}

	done := make(chan struct{})

	go func() {
		defer close(done)

		previous := vcsurl.Client
		vcsurl.Client = &client

		defer func() {
			vcsurl.Client = previous

			<-vcsurlSlot
		}()

		call()
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("repository lookup stopped: %w", ctx.Err())
	}
}

func (p *Parser) isRepo(ctx context.Context, u *url.URL) bool {
	var ok bool

	err := p.callVCS(ctx, func() { ok = vcsurl.IsRepo(u) })
	if err != nil {
		return false
	}

	return ok || p.isMercurialRepo(ctx, *u)
}

// Mercurial servers advertise the wire protocol on the same URL as the repository.
func (p *Parser) isMercurialRepo(ctx context.Context, u url.URL) bool {
	query := u.Query()
	query.Set("cmd", "capabilities")
	u.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return false
	}

	resp, err := p.client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()

	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))

	return err == nil && resp.StatusCode == http.StatusOK && mediaType == "application/mercurial-0.1"
}

// repositoryURL drops a trailing slash and a ".git" suffix from a repository
// URL. go-vcsurl builds the raw root by appending to the URL and strips
// ".git" only for some forges, so "https://gitlab.com/owner/repo.git" or
// "https://github.com/owner/repo/" would point at the wrong place.
func repositoryURL(u *url.URL) *url.URL {
	trimmed := *u
	trimmed.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), ".git")
	trimmed.RawPath = ""

	return &trimmed
}

func (p *Parser) getRawRoot(ctx context.Context, u *url.URL) (*url.URL, error) {
	var (
		root    *url.URL
		rootErr error
	)

	err := p.callVCS(ctx, func() { root, rootErr = vcsurl.GetRawRoot(repositoryURL(u), p.branch) })
	if err != nil {
		return nil, err
	}

	if rootErr != nil {
		return nil, fmt.Errorf("resolving repository root: %w", rootErr)
	}

	return root, nil
}

func (p *Parser) getRawFile(ctx context.Context, u *url.URL) *url.URL {
	var raw *url.URL

	if err := p.callVCS(ctx, func() { raw = vcsurl.GetRawFile(u) }); err != nil {
		return nil
	}

	return raw
}

// isHostProbe reports whether req is one of the requests go-vcsurl v2 sends
// to find out which software a host runs. It caches their outcome per host,
// a failed request included. Redirects remain part of the original probe.
func isHostProbe(req *http.Request) bool {
	for {
		if req.URL.Path == "/api" || req.URL.Path == "/swagger.v1.json" {
			return true
		}

		if req.Response == nil || req.Response.Request == nil {
			return false
		}

		req = req.Response.Request
	}
}

// contextTransport stops a request when ctx ends, on top of the context the
// request already has, except for the host probes. http.Client puts its Timeout in the request context,
// so replacing that context with ctx would drop the timeout.
type contextTransport struct {
	ctx  context.Context //nolint:containedctx // go-vcsurl offers no other way to pass it
	base http.RoundTripper
}

func (t *contextTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if isHostProbe(req) {
		return t.base.RoundTrip(req)
	}

	reqCtx, cancel := context.WithCancelCause(req.Context())
	//nolint:contextcheck // t.ctx is the caller's context, the request has its own
	stop := context.AfterFunc(t.ctx, func() { cancel(t.ctx.Err()) })

	release := func() {
		stop()
		cancel(nil)
	}

	resp, err := t.base.RoundTrip(req.WithContext(reqCtx))
	if err != nil {
		release()

		return nil, err
	}

	// The body is read after RoundTrip returns, so the request context has
	// to live until the caller closes it.
	resp.Body = &releaseOnClose{ReadCloser: resp.Body, release: release}

	return resp, nil
}

type releaseOnClose struct {
	io.ReadCloser

	once    sync.Once
	release func()
}

func (b *releaseOnClose) Close() error {
	err := b.ReadCloser.Close()
	b.once.Do(b.release)

	return err //nolint:wrapcheck // keeps the body's own error
}
