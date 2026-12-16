package publiccode

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"math/rand"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/publiccodeyml/libpubliccode/v5/data"
	netutil "github.com/publiccodeyml/libpubliccode/v5/internal"
)

func init() {
	image.RegisterFormat("png", "png", png.Decode, png.DecodeConfig)
}

var errMissingURLScheme = errors.New("missing URL scheme")

// downloadError is a failed request for a file the publiccode.yml points to.
// URL is the address requested, which may be a raw URL resolved from a
// relative path, and Err the cause, which does not name it.
type downloadError struct {
	URL string
	Err error
}

func (e *downloadError) Error() string {
	return fmt.Sprintf("downloading %s: %v", e.URL, e.Err)
}

func (e *downloadError) Unwrap() error {
	return e.Err
}

// oembedSchemes compiles the oEmbed provider patterns on the first video
// check, so importing the package doesn't pay for them.
var oembedSchemes = sync.OnceValue(compileOembedSchemes)

func compileOembedSchemes() []*regexp.Regexp {
	var schemes []string

	if err := json.Unmarshal(data.OembedSchemes, &schemes); err != nil {
		panic("failed to parse oEmbed schemes: " + err.Error()) //nolint:forbidigo,lll // embedded at compile time, a failure here is a programming error
	}

	patterns := make([]*regexp.Regexp, 0, len(schemes))

	for _, scheme := range schemes {
		patterns = append(patterns, regexp.MustCompile(oembedSchemePattern(scheme)))
	}

	return patterns
}

// oembedSchemePattern turns an oEmbed URL scheme into an anchored regular
// expression. A wildcard in the host matches subdomains only, so it stops at
// the characters that end the host; a wildcard elsewhere matches anything.
func oembedSchemePattern(scheme string) string {
	origin, rest := "", scheme

	if i := strings.Index(scheme, "://"); i >= 0 {
		end := i + len("://")
		if j := strings.Index(scheme[end:], "/"); j >= 0 {
			end += j
		} else {
			end = len(scheme)
		}

		origin, rest = scheme[:end], scheme[end:]
	}

	wildcard := regexp.QuoteMeta("*")
	origin = strings.ReplaceAll(regexp.QuoteMeta(origin), wildcard, `[^/?#]*`)
	rest = strings.ReplaceAll(regexp.QuoteMeta(rest), wildcard, `.*`)

	return "^" + origin + rest + "$"
}

func getBasicAuth(domain Domain) string {
	if len(domain.BasicAuth) > 0 {
		auth := domain.BasicAuth[rand.Intn(len(domain.BasicAuth))] //nolint:gosec,lll // G404: not security-sensitive, picks from pre-configured list

		return "Basic " + base64.StdEncoding.EncodeToString([]byte(auth))
	}

	return ""
}

// isHostInDomain reports whether the token of domain goes with a request to
// u: u is an https URL of a host in UseTokenFor. Plain http would send the
// token in cleartext, so those requests go without it.
func isHostInDomain(domain Domain, u string) bool {
	if len(domain.UseTokenFor) == 0 {
		return false
	}

	urlP, err := url.Parse(u)
	if err != nil || urlP.Scheme != "https" {
		return false
	}

	return slices.Contains(domain.UseTokenFor, urlP.Host)
}

func getHeaderFromDomain(domain Domain, url string) map[string]string {
	if !isHostInDomain(domain, url) {
		return nil
	}
	// Set BasicAuth header
	headers := make(map[string]string)
	headers["Authorization"] = getBasicAuth(domain)

	return headers
}

// isReachable checks whether the URL resource is reachable.
// An URL resource is reachable if it returns HTTP 200. Only the status
// counts, so the body is not downloaded. The error gives the cause and does
// not name the URL: callers name it.
func (p *Parser) isReachable(ctx context.Context, u url.URL) (bool, error) {
	// Don't check if we are running in WASM because we'd most likely
	// fail due to CORS errors.
	if runtime.GOARCH == "wasm" {
		return true, nil
	}

	if u.Scheme == "" {
		return false, errMissingURLScheme
	}

	key := u.String()

	if err, ok := p.urlChecks[key]; ok {
		return err == nil, err
	}

	err := p.httpclient.CheckWithContext(ctx, key, getHeaderFromDomain(p.domain, key))
	if err != nil {
		err = fmt.Errorf("%w", err)
	}

	if p.urlChecks != nil {
		p.urlChecks[key] = err
	}

	return err == nil, err
}

// withURLChecks returns a copy of p that checks each URL once, so the keys
// of one document that name the same URL, like the documentation of each
// description language, send one request. The copy lives for one
// validation only: p is shared across goroutines and remote content changes
// between parses.
func (p *Parser) withURLChecks() *Parser {
	parser := *p
	parser.urlChecks = make(map[string]error)

	return &parser
}

// toAbsoluteURL turns the passed string into an URL, trying to resolve
// code hosting URLs to their raw URL.
//
// It supports relative paths and turns them into remote URLs or file:// URLs
// depending on the value of baseURL.
func (p *Parser) toAbsoluteURL(ctx context.Context, file string, baseURL *url.URL, network bool) *url.URL {
	// Check if file is an absolute URL
	if uri, err := url.ParseRequestURI(file); err == nil {
		if !network {
			return nil
		}

		// this uses the network to detect the git branch
		if raw := p.getRawFile(ctx, uri); raw != nil {
			return raw
		}

		return uri
	}

	// A stream whose url has no known raw root has no base URL.
	if baseURL == nil {
		return nil
	}

	u := *baseURL
	u.Path = path.Join(u.Path, file)

	return &u
}

// resolveFile runs toAbsoluteURL and adds a warning to vr when file is a
// relative path with no base URL to resolve it against, so the user knows
// it was not checked.
func (p *Parser) resolveFile(
	ctx context.Context, key, file string, baseURL *url.URL, network bool, vr *ValidationResults,
) *url.URL {
	u := p.toAbsoluteURL(ctx, file, baseURL, network)
	if u == nil && baseURL == nil {
		*vr = append(*vr, newValidationWarningf(
			key, "'%s' not checked: the raw files of the url repository can't be located, "+
				"set a base URL to check relative paths", file,
		))
	}

	return u
}

// fileExists returns true if the file resource exists.
func (p *Parser) fileExists(ctx context.Context, u url.URL, network bool) (bool, error) {
	// Don't check if we are running in WASM because there's no stat(2) there
	if runtime.GOARCH == "wasm" {
		return true, nil
	}

	// If we have an absolute local path, perform validation on it, otherwise do it
	// on the remote URL if any. If none are available, validation is skipped.
	if u.Scheme == "file" {
		_, err := os.Stat(u.Path)
		if err != nil {
			err = fmt.Errorf("no such file: %s", netutil.DisplayURL(&u)) //nolint:err113 // dynamic message with path context
		}

		return err == nil, err
	}

	if network {
		reachable, err := p.isReachable(ctx, u)

		return reachable, err
	}

	return true, nil
}

// isImageFile check whether the string is a valid image. It also checks if the file exists.
// It returns true if it is an image or false if it's not and an error, if any.
func (p *Parser) isImageFile(ctx context.Context, u url.URL, network bool) (bool, error) {
	validExt := []string{".png", ".jpg", ".jpeg", ".webp", ".avif"}
	ext := strings.ToLower(filepath.Ext(u.Path))

	if !slices.Contains(validExt, ext) {
		return false, fmt.Errorf("invalid file extension for: %s", netutil.DisplayURL(&u)) //nolint:err113,lll // dynamic message with path context
	}

	exists, err := p.fileExists(ctx, u, network)
	if !exists && u.Scheme != "file" && u.Scheme != "" {
		return false, &downloadError{URL: netutil.DisplayURL(&u), Err: err}
	}

	return exists, err
}

// validLogo returns true if the file path in value is a valid logo.
// It also checks if the file exists.
func (p *Parser) validLogo(ctx context.Context, u url.URL, network bool) (bool, error) {
	validExt := []string{".svg", ".svgz", ".png", ".jpg", ".jpeg", ".webp", ".avif"}
	ext := strings.ToLower(filepath.Ext(u.Path))

	// Check for valid extension.
	if !slices.Contains(validExt, ext) {
		return false, fmt.Errorf("invalid file extension for: %s", netutil.DisplayURL(&u)) //nolint:err113,lll // dynamic message with path context
	}

	var content io.Reader

	if u.Scheme == "file" {
		if exists, err := p.fileExists(ctx, u, network); !exists {
			return false, err
		}

		if ext != ".png" {
			return true, nil
		}

		f, err := os.Open(u.Path)
		if err != nil {
			return false, fmt.Errorf("opening %s: %w", u.Path, err)
		}

		defer f.Close()

		content = f
	} else {
		if !network {
			return true, nil
		}

		body, err := p.httpclient.GetWithContext(ctx, u.String(), getHeaderFromDomain(p.domain, u.String()))
		if err != nil {
			return false, fmt.Errorf("downloading %s: %w", netutil.DisplayURL(&u), err)
		}

		content = bytes.NewReader(body)
	}

	if ext == ".png" {
		if _, _, err := image.DecodeConfig(content); err != nil {
			return false, fmt.Errorf("%w", err)
		}
	}

	return true, nil
}

func matchesOembedScheme(link string) bool {
	for _, re := range oembedSchemes() {
		if re.MatchString(link) {
			return true
		}
	}

	return false
}

// checkOEmbedURL returns whether the link is from a valid oEmbed provider.
// Reference: https://oembed.com/providers.json
func (p *Parser) checkOEmbedURL(url *url.URL) error {
	link := url.String()

	if !matchesOembedScheme(link) {
		return fmt.Errorf("invalid oEmbed link: %s", link) //nolint:err113 // dynamic message with URL context
	}

	return nil
}
