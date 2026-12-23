package publiccode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-playground/locales/en"
	ut "github.com/go-playground/universal-translator"
	"github.com/go-playground/validator/v10"
	en_translations "github.com/go-playground/validator/v10/translations/en"
	yaml "github.com/goccy/go-yaml"
	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
	urlutil "github.com/publiccodeyml/libpubliccode/v5/internal"
	"github.com/publiccodeyml/libpubliccode/v5/internal/httpclient"
	publiccodeValidator "github.com/publiccodeyml/libpubliccode/v5/validators"
)

// Build Validator and Translator once at package init.
var (
	sharedValidate *validator.Validate
	sharedTrans    ut.Translator
)

func init() {
	sharedValidate = publiccodeValidator.New()

	enLocale := en.New()
	uni := ut.New(enLocale, enLocale)

	sharedTrans, _ = uni.GetTranslator("en")
	_ = en_translations.RegisterDefaultTranslations(sharedValidate, sharedTrans)
	_ = publiccodeValidator.RegisterLocalErrorMessages(sharedValidate, sharedTrans)
}

var errHTTPStatus = errors.New("unexpected HTTP status")

var reMapKey = regexp.MustCompile(`\[([[:alpha:]]+)\]`)

// ParserConfig configures parsing and validation of publiccode.yml files.
type ParserConfig struct {
	// DisableNetwork disables all network tests (eg. URL existence). This
	// results in much faster parsing.
	DisableNetwork bool

	// DisableExternalChecks disables ALL the additional checks on external files
	// and resources, local or remote (eg. existence, images actually being images, etc.).
	//
	// It implies DisableNetwork = true.
	DisableExternalChecks bool

	// Domain will have domain specific settings, including basic auth if provided
	// this will avoid strong quota limit imposed by code hosting platform
	Domain Domain

	// Branch is the branch of the repository in the url key that relative
	// files (eg. logo) are read from. It only applies to ParseStream with
	// network checks on and no BaseURL, when the parser takes the base of
	// relative files from url. If empty, the parser asks the code hosting
	// platform for the default branch.
	Branch string

	// The URL used as base of relative files in publiccode.yml (eg. logo)
	// It can also be a local directory path.
	BaseURL string

	// Timeout is the maximum duration for each HTTP request during external checks.
	// Defaults to 30s if zero.
	Timeout time.Duration

	// UserAgent is sent in the User-Agent header of every request made during
	// the external checks. It defaults to [UserAgent], which names this library
	// and its version.
	//
	// Programs embedding the parser are encouraged to identify themselves here,
	// so that the administrators of the sites being checked can tell their
	// traffic apart and allow it.
	UserAgent string

	// AllowNetworkToPrivateHosts allows the external checks to connect to
	// non-public addresses (loopback, private, link-local, ...).
	//
	// It is false by default so that URLs coming from an untrusted
	// publiccode.yml cannot be abused to perform SSRF against internal services
	// or cloud metadata endpoints. Enable it only when the input is trusted
	// (or in tests targeting a local server). A proxy set in HTTP_PROXY or
	// HTTPS_PROXY can have a private address. The parser still checks the
	// addresses of each target host, but the proxy resolves the host again, so
	// it needs its own filtering when its DNS answers can differ.
	AllowNetworkToPrivateHosts bool
}

const defaultHTTPTimeout = 30 * time.Second

// Parser is a helper class for parsing publiccode.yml files.
type Parser struct {
	disableNetwork        bool
	disableExternalChecks bool
	domain                Domain
	branch                string
	baseURL               *url.URL
	client                *http.Client
	httpclient            *httpclient.Client

	// urlChecks keeps the outcome of each isReachable call by URL. It is nil
	// on the Parser callers share and set on the copy that validates the
	// fields of one document. See withURLChecks.
	urlChecks map[string]error
}

// Domain is a single code hosting service.
type Domain struct {
	// Domains.yml data
	Host string `yaml:"host"`
	// UseTokenFor lists the hosts that get one of BasicAuth in an
	// Authorization header. Only https URLs of these hosts get it.
	UseTokenFor []string `yaml:"use-token-for"`
	BasicAuth   []string `yaml:"basic-auth"`
}

// NewParser initializes and returns a new Parser object following the settings in
// ParserConfig.
func NewParser(config ParserConfig) (*Parser, error) {
	if config.DisableExternalChecks {
		config.DisableNetwork = true
	}

	timeout := config.Timeout
	if timeout == 0 {
		timeout = defaultHTTPTimeout
	}

	// Hardened HTTP client: refuses connections to non-public addresses (SSRF)
	// and caps the size of each response (resource exhaustion). It also sets the
	// User-Agent, which covers both the requests built here and the ones built
	// by the internal httpclient and by go-vcsurl, since they all go through
	// this client. See internal/safehttp.go.
	httpClient := urlutil.SafeHTTPClient(
		timeout,
		config.AllowNetworkToPrivateHosts,
		urlutil.WithUserAgent(config.UserAgent),
	)
	p := Parser{
		disableNetwork:        config.DisableNetwork,
		disableExternalChecks: config.DisableExternalChecks,
		domain:                config.Domain,
		branch:                config.Branch,
		client:                httpClient,
		httpclient:            httpclient.New(httpClient),
	}

	if config.BaseURL != "" {
		var err error
		if p.baseURL, err = toURL(config.BaseURL); err != nil {
			return nil, err
		}
	}

	return &p, nil
}

// NewDefaultParser initializes and returns a new Parser object with default settings.
func NewDefaultParser() (*Parser, error) {
	return NewParser(ParserConfig{})
}

// ParseStream reads and validates a publiccode.yml file from in.
// It returns a non-nil [ValidationResults] error when validation produces errors
// or warnings, including when there are only warnings. Call
// [ValidationResults.HasErrors] to tell whether the file is valid, or inspect
// each result for [ValidationError] or [ValidationWarning] to distinguish them.
//
// The returned [PublicCode] may be nil if parsing fails before decoding.
// A non-nil PublicCode does not imply that validation succeeded.
func (p *Parser) ParseStream(in io.Reader) (PublicCode, error) {
	return p.ParseStreamWithContext(context.Background(), in)
}

// ParseStreamWithContext is [Parser.ParseStream] with a context. The external
// checks stop when ctx is cancelled or reaches its deadline, including the
// waits between retries when a host rate limits the requests.
//
// When ctx ends before the parser returns, the results can hold checks that
// were cut short, so it returns a nil [PublicCode] and an error wrapping
// ctx.Err() instead of [ValidationResults].
func (p *Parser) ParseStreamWithContext(ctx context.Context, in io.Reader) (PublicCode, error) {
	return p.parseStream(ctx, in, nil, "")
}

// Parse reads and validates a publiccode.yml file from a local path or an HTTP(S) URL.
// Local paths may be absolute or relative to the current working directory.
// Remote files are fetched with GET. A response status outside 2xx returns an error.
// The URL must serve the raw file contents. Repository page URLs, such as GitHub
// blob URLs, are not converted to raw file URLs.
//
// Use [Parser.ParseStream] to parse data from an io.Reader.
//
// Like ParseStream, Parse returns a non-nil [ValidationResults] error for
// warnings as well as validation errors. Call [ValidationResults.HasErrors], or
// inspect each result for [ValidationError] or [ValidationWarning], before deciding
// whether to accept the returned [PublicCode].
// A non-nil PublicCode does not imply that validation succeeded. Errors opening
// or fetching the file return a nil PublicCode and an error outside ValidationResults.
func (p *Parser) Parse(uri string) (PublicCode, error) {
	return p.ParseWithContext(context.Background(), uri)
}

// ParseWithContext is [Parser.Parse] with a context. The context stops the
// fetch of a remote file and the external checks, including the waits
// between retries when a host rate limits the requests.
//
// When ctx ends before the parser returns, it returns a nil [PublicCode] and
// an error wrapping ctx.Err(), as [Parser.ParseStreamWithContext] does.
func (p *Parser) ParseWithContext(ctx context.Context, uri string) (PublicCode, error) {
	var stream io.ReadCloser

	fileURL, err := toURL(uri)
	if err != nil {
		return nil, fmt.Errorf("invalid URL '%s': %w", uri, err)
	}

	fileName := diagnosticFileName(uri, fileURL)

	if fileURL.Scheme == "file" {
		stream, err = os.Open(fileURL.Path)
		if err != nil {
			return nil, fmt.Errorf("can't open file '%s': %w", fileURL.Path, err)
		}
	} else {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, uri, nil)
		if err != nil {
			return nil, fmt.Errorf("can't build GET request for '%s': %w", uri, err)
		}

		resp, err := p.client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("can't GET '%s': %w", uri, err)
		}

		// A server answering 404 or 500 can send a body that is valid YAML,
		// and decoding it would validate a document that was never fetched.
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			_ = resp.Body.Close()

			return nil, fmt.Errorf("can't GET '%s': %w %s", uri, errHTTPStatus, resp.Status)
		}

		stream = resp.Body

		// Relative files sit beside the file that was served, not beside
		// the address that redirected to it. The client only follows
		// redirects to http and https addresses, whose paths are absolute
		// or empty for the root of the host.
		served := resp.Request.URL

		servedPath := served.Path
		if servedPath == "" {
			servedPath = "/"
		}

		if strings.HasPrefix(servedPath, "/") {
			fileURL = &url.URL{
				Scheme: served.Scheme, User: served.User, Host: served.Host, Path: servedPath,
				RawQuery: served.RawQuery, ForceQuery: served.ForceQuery,
			}
		}
	}

	defer stream.Close()

	return p.parseStream(ctx, stream, fileURL, fileName)
}

func (p *Parser) parseStream(ctx context.Context, in io.Reader, fileURL *url.URL, fileName string) (PublicCode, error) {
	publiccode, err := p.parseAndValidate(ctx, in, fileURL)

	// A check stopped by ctx reports a reachability error that says nothing
	// about the file, so none of the results can be trusted.
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, fmt.Errorf("validation stopped: %w", ctxErr)
	}

	if results, ok := errors.AsType[ValidationResults](err); ok {
		setFileName(results, fileName)
	}

	return publiccode, err
}

// diagnosticFileName returns the name to report in the diagnostics for uri,
// which toURL resolved to fileURL. A local path is kept as passed, so that an
// editor following the errorformat output opens the validated file from the
// same working directory. A URL keeps only its last path segment, because the
// errorformat prefix ends at the first colon and a whole URL there would send
// an editor nowhere.
func diagnosticFileName(uri string, fileURL *url.URL) string {
	if fileURL.Scheme == "file" {
		return uri
	}

	name := path.Base(fileURL.Path)

	// Base() answers "." for an empty path and "/" for the root, neither of
	// which is a file name.
	if name == "." || name == "/" {
		return ""
	}

	return name
}

// setFileName records name on every diagnostic in results. Both diagnostic
// types are values, so each one has to be written back into the slice.
func setFileName(results ValidationResults, name string) {
	if name == "" {
		return
	}

	for i, result := range results {
		var valErr ValidationError

		var valWarn ValidationWarning

		switch {
		case errors.As(result, &valErr):
			valErr.File = name
			results[i] = valErr
		case errors.As(result, &valWarn):
			valWarn.File = name
			results[i] = valWarn
		}
	}
}

func (p *Parser) parseAndValidate( //nolint:maintidx
	ctx context.Context, in io.Reader, fileURL *url.URL,
) (PublicCode, error) {
	b, err := io.ReadAll(in)
	if err != nil {
		return nil, ValidationResults{newValidationErrorf("", "Can't read the stream: %v", err)}
	}

	if !utf8.Valid(b) {
		return nil, ValidationResults{newValidationError("", "Invalid UTF-8")}
	}

	// YAML 1.2 allows a leading byte order mark, but the AST parser
	// rejects it as content.
	b = bytes.TrimPrefix(b, []byte("\xef\xbb\xbf"))

	// Parse the YAML into an AST so we can look up line/column positions and
	// detect structural issues (multi-document, empty file, syntax errors).
	tokens := lexer.Tokenize(string(b))

	// The parser takes memory quadratic in the nesting depth, so check the
	// depth on the tokens before parsing them. Parse reports invalid tokens
	// before it builds anything.
	if tokens.InvalidToken() == nil {
		if tk := findNestingOverflow(tokens); tk != nil {
			return nil, ValidationResults{ValidationError{
				Key:         "",
				Description: fmt.Sprintf("YAML collections nest deeper than %d levels", maxNestingDepth),
				Line:        tk.Position.Line,
				Column:      tk.Position.Column,
			}}
		}

		// The parser also takes time quadratic in the keys of a mapping.
		if tk := findMappingOverflow(tokens); tk != nil {
			return nil, ValidationResults{ValidationError{
				Key:         "",
				Description: fmt.Sprintf("YAML mapping has more than %d keys", maxMappingKeys),
				Line:        tk.Position.Line,
				Column:      tk.Position.Column,
			}}
		}
	}

	file, err := parser.Parse(tokens, 0)
	if err != nil {
		// Point users who supplied an HTML page to the raw file URL
		// instead of reporting a YAML syntax error.
		if htmlErr := htmlPageError(b); htmlErr != nil {
			return nil, ValidationResults{htmlErr}
		}

		if se, ok := errors.AsType[*yaml.SyntaxError](err); ok {
			line, column := 0, 0
			if tok := se.GetToken(); tok != nil && tok.Position != nil {
				line, column = tok.Position.Line, tok.Position.Column
			}

			description := se.GetMessage()
			if d, l, c := tabIndentedDescription(b, se.GetToken()); d != "" {
				description, line, column = d, l, c
			} else if d, l, c := unindentedBlockDescription(se.GetToken()); d != "" {
				description, line, column = d, l, c
			} else if d, l, c := overIndentedDescription(description, se.GetToken()); d != "" {
				description, line, column = d, l, c
			}

			return nil, ValidationResults{ValidationError{
				Key:         "",
				Description: description,
				Line:        line,
				Column:      column,
			}}
		}

		return nil, ValidationResults{newValidationError("", err.Error())}
	}

	dropLeadingDirectives(file)

	if len(file.Docs) == 0 || file.Docs[0].Body == nil {
		return nil, ValidationResults{newValidationError("publiccodeYmlVersion", "publiccodeYmlVersion is a required field")}
	}

	if len(file.Docs) > 1 {
		return nil, ValidationResults{secondDocumentError(file.Docs[0], file.Docs[1])}
	}

	if err := notMappingError(file.Docs[0].Body, b); err != nil {
		return nil, ValidationResults{err}
	}

	// Decoding copies the value at each alias, so check how much the
	// aliases add before decoding anything.
	if alias := findAliasOverflow(file.Docs[0].Body); alias != nil {
		tok := alias.GetToken()

		return nil, ValidationResults{ValidationError{
			Key:         findKeyAtLine(file.Docs[0].Body, tok.Position.Line, ""),
			Description: alias.description,
			Line:        tok.Position.Line,
			Column:      tok.Position.Column,
		}}
	}

	// Extract publiccodeYmlVersion from the AST.
	versionPath, err := yaml.PathString("$.publiccodeYmlVersion")
	if err != nil {
		return nil, ValidationResults{newValidationError("", err.Error())}
	}

	versionNode, err := versionPath.FilterFile(file)
	if err != nil || versionNode == nil {
		return nil, ValidationResults{newValidationError("publiccodeYmlVersion", "publiccodeYmlVersion is a required field")}
	}

	strNode, ok := versionNode.(*ast.StringNode)
	if !ok {
		line, column := getPositionInFile("publiccodeYmlVersion", file)

		return nil, ValidationResults{ValidationError{
			Key:         "publiccodeYmlVersion",
			Description: mustBeString,
			Line:        line,
			Column:      column,
		}}
	}

	version := strNode.Value

	if !slices.Contains(SupportedVersions, version) {
		line, column := getPositionInFile("publiccodeYmlVersion", file)

		return nil, ValidationResults{ValidationError{
			Key: "publiccodeYmlVersion",
			Description: fmt.Sprintf(
				"unsupported version: '%s'. Supported versions: %s",
				version,
				strings.Join(SupportedVersions, ", "),
			),
			Line:   line,
			Column: column,
		}}
	}

	var ve ValidationResults

	latestVersion := SupportedVersions[len(SupportedVersions)-1]
	if version != "0" && version != latestVersion && !strings.HasPrefix(version, latestVersion+".") {
		line, column := getPositionInFile("publiccodeYmlVersion", file)

		ve = append(ve, ValidationWarning{
			Key: "publiccodeYmlVersion",
			Description: fmt.Sprintf(
				"v%s is not the latest version, use '0'. Parsing this file as v%s.",
				version,
				latestVersion,
			),
			Line:   line,
			Column: column,
		})
	}

	var publiccode PublicCode

	var validateFields validateFn

	var (
		decodeResults ValidationResults
		replaced      positionSet
	)

	if version[0] == '0' {
		v0 := &PublicCodeV0{}
		validateFields = validateFieldsV0

		decodeResults, replaced = decode(ctx, b, v0, file)

		if isBasedOnIsString(file) {
			line, column := getPositionInFile("isBasedOn", file)

			ve = append(ve, ValidationWarning{
				Key: "isBasedOn",
				Description: "The single string form is DEPRECATED and will be removed in v1. " +
					"Use a one element array instead",
				Line:   line,
				Column: column,
			})
		}

		publiccode = v0
	} else {
		v1 := &PublicCodeV1{}
		validateFields = validateFieldsV1

		decodeResults, replaced = decode(ctx, b, v1, file)
		publiccode = v1
	}

	if decodeResults != nil {
		sortByPosition(decodeResults)
		ve = append(ve, decodeResults...)
	}

	wrongTypes := newWrongTypeFinder(file, replaced)

	err = sharedValidate.Struct(publiccode)
	if err != nil {
		if validationErrs, ok := errors.AsType[validator.ValidationErrors](err); ok {
			structResults := make(ValidationResults, 0, len(validationErrs))

			for _, err := range validationErrs {
				key := strings.SplitN(err.Namespace(), ".", 2)[1]
				key = reMapKey.ReplaceAllString(key, ".$1")

				// The wrong type error already names this value, or the rule
				// compared against the placeholder that replaced it.
				if wrongTypes.covers(key) || dependsOnWrongType(err, key, publiccode, wrongTypes) {
					continue
				}

				line, column := getPositionInFile(key, file)

				structResults = append(structResults, ValidationError{
					Key:         key,
					Description: err.Translate(sharedTrans),
					Line:        line,
					Column:      column,
				})
			}

			sortByPosition(structResults)
			ve = append(ve, structResults...)
		}
	}

	// Compute the base URL for this call without mutating p (goroutine-safety).
	var currentBaseURL *url.URL

	// baseURL was not set by the user (with ParserConfig{BaseURL: "..."})),
	// We need a base URL to perform external checks on relative files (eg. logo).
	if p.baseURL == nil {
		// If we parsed from an actual local or remote file, use its dir
		if fileURL != nil {
			u := *fileURL

			currentBaseURL = &u
			currentBaseURL.Path = path.Dir(fileURL.Path)
		}
	} else {
		u := *p.baseURL

		currentBaseURL = &u
	}

	// Still no base URL: we parsed from a stream, try to use the publiccode.yml's `url` field.
	// go-vcsurl only knows some forges, so the raw root may stay unknown. Only
	// relative paths need it: they stay unchecked, with a warning, and every
	// other key is still validated.
	rawRootUnknown := false

	if currentBaseURL == nil && !p.disableNetwork && publiccode.Url() != nil {
		rawRoot, err := p.getRawRoot(ctx, (*url.URL)(publiccode.Url()))
		if err != nil {
			rawRootUnknown = true
		} else {
			currentBaseURL = rawRoot
		}
	}

	// Still no base URL: DisableNetwork is true, use the current working directory as a fallback
	if currentBaseURL == nil && !rawRootUnknown {
		cwd, err := os.Getwd()
		if err != nil {
			ve = append(ve, newValidationErrorf("", "no baseURL set and failed to get working directory: %s", err))

			return asPublicCode(publiccode), ve
		}

		currentBaseURL = &url.URL{Scheme: "file", Path: cwd}
	}

	if err = validateFields(ctx, publiccode, p, ve, !p.disableNetwork, currentBaseURL); err != nil {
		if vr, ok := errors.AsType[ValidationResults](err); ok {
			fieldResults := make(ValidationResults, 0, len(vr))

			for _, result := range vr {
				var valErr ValidationError

				var valWarn ValidationWarning

				switch {
				case errors.As(result, &valErr):
					// Recovery replaced the wrong value, so this check saw a placeholder.
					if wrongTypes.covers(valErr.Key) {
						continue
					}

					valErr.Line, valErr.Column = getPositionInFile(valErr.Key, file)
					fieldResults = append(fieldResults, valErr)
				case errors.As(result, &valWarn):
					valWarn.Line, valWarn.Column = getPositionInFile(valWarn.Key, file)
					fieldResults = append(fieldResults, valWarn)
				}
			}

			sortByPosition(fieldResults)
			ve = append(ve, fieldResults...)
		}
	}

	// v0: Copy data from deprecated fields to the canonical ones, where possible
	if v0, ok := publiccode.(*PublicCodeV0); ok {
		// Auto-copy the deprecated field into the new one, so we can guarantee
		// to the user that `IT` is always the field to check
		if v0.It != nil && v0.IT == nil {
			v0.IT = v0.It
		}

		it := v0.IT

		// Auto-copy the deprecated field into the new one, so we can guarantee
		// to the user that `organisation` is always the field to check
		if it != nil && it.Riuso.CodiceIPA != "" && v0.Organisation == nil {
			v0.Organisation = &OrganisationV0{}

			v0.Organisation.URI = "urn:x-italian-pa:" + it.Riuso.CodiceIPA
			v0.Organisation.Name = v0.Legal.RepoOwner
		}
	}

	if len(ve) == 0 {
		return asPublicCode(publiccode), nil
	}

	return asPublicCode(publiccode), ve
}

// Ensure the returned value implements PublicCode as a struct, not as a pointer.
func asPublicCode(pc PublicCode) PublicCode {
	switch v := pc.(type) {
	case *PublicCodeV0:
		return *v
	default:
		return v
	}
}

// go-yaml represents directives before the document start as separate documents.
// Keep empty documents and any document with explicit boundaries in the count.
func dropLeadingDirectives(file *ast.File) {
	for len(file.Docs) > 0 {
		doc := file.Docs[0]
		if _, ok := doc.Body.(*ast.DirectiveNode); !ok || doc.Start != nil || doc.End != nil {
			return
		}

		file.Docs = file.Docs[1:]
	}
}

// getPositionInFile returns the line and column of the key in the YAML AST.
// Uses dot notation (e.g. "organisation.name") with optional array
// indices (e.g. "localisation.availableLanguages[0]").
func getPositionInFile(key string, file *ast.File) (int, int) {
	if len(file.Docs) == 0 || file.Docs[0].Body == nil {
		return 0, 0
	}

	parts := splitKeyParts(key)
	if len(parts) == 0 {
		return 0, 0
	}

	line, col := findKeyPos(file.Docs[0].Body, parts)

	return line, col
}

// isBasedOnIsString reports whether the top level isBasedOn is a single
// string. It has to look at the AST because UrlOrUrlArray folds both forms
// into a slice, losing which one was used.
func isBasedOnIsString(file *ast.File) bool {
	if len(file.Docs) == 0 {
		return false
	}

	root, ok := file.Docs[0].Body.(*ast.MappingNode)
	if !ok {
		return false
	}

	for _, mv := range root.Values {
		if tok := mv.Key.GetToken(); tok != nil && tok.Value == "isBasedOn" {
			value := mv.Value
			if tag, ok := value.(*ast.TagNode); ok {
				value = tag.Value
			}

			_, isString := value.(*ast.StringNode)

			return isString
		}
	}

	return false
}

// splitKeyParts splits a dot-separated key path into parts, preserving array
// indices. Eg. "a.b[0].c" -> ["a", "b[0]", "c"].
func splitKeyParts(key string) []string {
	return strings.Split(key, ".")
}

// findKeyPos traverses the AST and returns the position of the key node
// identified by parts. Returns 0,0 if not found.
func findKeyPos(node ast.Node, parts []string) (int, int) {
	if node == nil || len(parts) == 0 {
		return 0, 0
	}

	//nolint:gosec // parts is nonempty, checked above.
	part := parts[0]

	arrayIdx := -1
	stringKey := ""
	basePart := part

	// Parse array index "foo[0]" or string map key "foo[en-US]".
	if idx := strings.LastIndex(part, "["); idx >= 0 && strings.HasSuffix(part, "]") {
		idxStr := part[idx+1 : len(part)-1]
		n := 0
		valid := len(idxStr) > 0

		for _, c := range idxStr {
			if c < '0' || c > '9' {
				valid = false

				break
			}

			n = n*10 + int(c-'0')
		}

		if valid {
			arrayIdx = n
			basePart = part[:idx]
		} else if len(idxStr) > 0 {
			stringKey = idxStr
			basePart = part[:idx]
		}
	}

	switch n := untagged(node).(type) {
	case *ast.MappingNode:
		for _, mv := range n.Values {
			tok := mv.Key.GetToken()
			if tok == nil {
				continue
			}

			keyVal := tok.Value

			if keyVal != basePart {
				continue
			}

			if arrayIdx >= 0 {
				// Navigate into the sequence at this index.
				seq, ok := untagged(mv.Value).(*ast.SequenceNode)
				if !ok || arrayIdx >= len(seq.Values) {
					// Value is not a sequence or index out of bounds:
					// fall back to the key's own position.
					if tok := mv.Key.GetToken(); tok != nil {
						return tok.Position.Line, tok.Position.Column
					}

					return 0, 0
				}

				elem := seq.Values[arrayIdx]

				if len(parts) == 1 {
					tok := elem.GetToken()
					if mapping, ok := elem.(*ast.MappingNode); ok && !mapping.IsFlowStyle && len(mapping.Values) > 0 {
						tok = mapping.Values[0].Key.GetToken()
					}

					if tok != nil {
						return tok.Position.Line, tok.Position.Column
					}

					return 0, 0
				}

				//nolint:gosec // parts is nonempty at entry, and the single part case returns above.
				return findKeyPos(elem, parts[1:])
			}

			if stringKey != "" {
				// Non-numeric bracket key (eg. "description[en-US]"): navigate
				// into the value treating the bracket content as the next key.
				//nolint:gosec // parts is nonempty at entry.
				return findKeyPos(mv.Value, append([]string{stringKey}, parts[1:]...))
			}

			if len(parts) == 1 {
				tok := mv.Key.GetToken()

				return tok.Position.Line, tok.Position.Column
			}

			//nolint:gosec // parts is nonempty at entry, and the single part case returns above.
			return findKeyPos(mv.Value, parts[1:])
		}

		// Key not found.
		// For flow mappings ({...}) return the '{' token (e.g. "legal: {}" when
		// "legal.license" is missing).
		if n.IsFlowStyle {
			if tok := n.GetToken(); tok != nil {
				return tok.Position.Line, tok.Position.Column
			}
		}
		// For block mappings, only fall back to the first child key when this is
		// the final key segment. Mid path misses (e.g. "legal" not found while
		// looking for "legal.license") return 0,0 because we have no useful anchor.
		if len(parts) == 1 && len(n.Values) > 0 {
			if tok := n.Values[0].Key.GetToken(); tok != nil {
				return tok.Position.Line, tok.Position.Column
			}
		}
	case *ast.DocumentNode:
		return findKeyPos(n.Body, parts)
	case nil:
		return 0, 0
	default:
		// Node is a scalar or unexpected type
		// Return the node's own token so the position points to the
		// mistyped value.
		if tok := n.GetToken(); tok != nil {
			return tok.Position.Line, tok.Position.Column
		}
	}

	return 0, 0
}

// untagged returns the value behind the anchors and tags in front of node.
func untagged(node ast.Node) ast.Node { //nolint:ireturn // the result can be any kind of node
	for {
		switch n := node.(type) {
		case *ast.AnchorNode:
			node = n.Value
		case *ast.TagNode:
			node = n.Value
		default:
			return node
		}
	}
}

// findKeyAtLine traverses the AST and returns the dot-separated YAML
// key path for the node whose key token is at the given line.
func findKeyAtLine(node ast.Node, targetLine int, prefix string) string {
	if node == nil {
		return ""
	}

	switch n := node.(type) {
	case *ast.MappingNode:
		for _, mv := range n.Values {
			if result := findKeyAtLine(mv, targetLine, prefix); result != "" {
				return result
			}
		}
	case *ast.MappingValueNode:
		keyTok := n.Key.GetToken()
		if keyTok == nil {
			return ""
		}

		var fullKey string

		if prefix == "" {
			fullKey = keyTok.Value
		} else {
			fullKey = prefix + "." + keyTok.Value
		}

		if keyTok.Position == nil || keyTok.Position.Line == targetLine {
			return fullKey
		}

		if result := findKeyAtLine(n.Value, targetLine, fullKey); result != "" {
			return result
		}
	case *ast.SequenceNode:
		for i, entry := range n.Values {
			seqKey := fmt.Sprintf("%s[%d]", prefix, i)

			if tok := entry.GetToken(); tok != nil && tok.Position != nil && tok.Position.Line == targetLine {
				return seqKey
			}

			if result := findKeyAtLine(entry, targetLine, seqKey); result != "" {
				return result
			}
		}
	case *ast.DocumentNode:
		return findKeyAtLine(n.Body, targetLine, prefix)
	case *ast.AnchorNode:
		return findKeyAtLine(n.Value, targetLine, prefix)
	}

	return ""
}

// decode decodes the parsed file into publiccode and returns any decode errors
// (type mismatches, unknown fields, syntax errors) as ValidationResults.
//
// The decoder stops at its first error and leaves the enclosing mapping or
// list unset, so every later value would be lost and struct validation would
// report present keys as missing. After each error the offending value is
// dropped from a private copy of the AST and decoding starts again.
//
// The second return value holds the positions of the values that had the wrong
// type and were replaced with null.
func decode[T any](ctx context.Context, data []byte, publiccode *T, file *ast.File) (ValidationResults, positionSet) {
	var ve ValidationResults

	// Positions in the copy match the ones in file, which is left untouched
	// for later lookups.
	work, err := parser.ParseBytes(data, 0)
	if err != nil || len(work.Docs) == 0 {
		return ValidationResults{newValidationError("", "YAML decoding failed")}, nil
	}

	dropLeadingDirectives(work)

	unknownKeys := findUnknownKeys(work.Docs[0].Body, reflect.TypeFor[T]())
	for _, key := range unknownKeys {
		if key.entry != nil {
			quoteKey(key)
		}

		ve = append(ve, ValidationError{
			Key: key.path, Description: fmt.Sprintf("unknown field %q", key.name),
			Line: key.token.Position.Line, Column: key.token.Position.Column,
		})
	}

	// The decoder can point at an anchor's value when an alias has the
	// wrong type. Check those uses before recovery can erase the anchor.
	aliasErrors, wrongTypes := dropWrongTypeAliases(
		work.Docs[0].Body, reflect.TypeFor[T](), file, aliasCheckBytes/max(len(data), 1),
	)
	ve = append(ve, aliasErrors...)

	mergeErrors := keysBeforeMergeErrors(work.Docs[0].Body)

	var (
		last T
		read int
	)

	for retry := false; ; retry = true {
		var zero T

		*publiccode = zero

		err := decodeNode(work.Docs[0].Body, publiccode)
		if err == nil {
			return append(ve, mergeErrors...), wrongTypes
		}

		var (
			unknownErr *yaml.UnknownFieldError
			yamlErr    yaml.Error
			dropped    *token.Token
		)

		switch {
		case errors.As(err, &unknownErr):
			var key string

			key, dropped = dropNode(work.Docs[0], unknownErr.Token, true)
			if len(unknownKeys) == 0 {
				ve = append(ve, decodeError(file, key, unknownErr.Token, unknownErr.Message))
			}
		case errors.As(err, &yamlErr):
			var key string

			tok := yamlErr.GetToken()
			if nodeErr, ok := errors.AsType[*yaml.UnexpectedNodeTypeError](err); ok && nodeErr.Expected == ast.MappingType {
				if alias := findMergedAlias(work.Docs[0].Body, tok); alias != nil {
					tok = alias.GetToken()
				}
			}

			description := wrongTypeGeneric
			if !sharedValue(work.Docs[0], tok, false) {
				description = wrongTypeDescription(yamlErr)
			}

			key, dropped = dropNode(work.Docs[0], tok, false)
			ve = append(ve, decodeError(file, key, tok, description))

			if dropped != nil {
				wrongTypes[*dropped.Position] = true
			}
		default:
			// An error the decoder hits before setting anything, on a
			// retry, must not discard what the previous attempt decoded.
			if retry && reflect.ValueOf(publiccode).Elem().IsZero() {
				*publiccode = last
			}

			return append(ve, newValidationError("", err.Error())), wrongTypes
		}

		last = *publiccode
		read += len(data)

		// Each retry decodes the whole file again, so many wrong values
		// in a small file take long. Past the budget the remaining values
		// stay unset, as they did before retries existed.
		if dropped == nil || ctx.Err() != nil || read > decodeRetryBytes {
			return append(ve, mergeErrors...), wrongTypes
		}
	}
}

const (
	mustBeString     = "must be a string"
	wrongTypeGeneric = "wrong type for this field"
)

// wrongTypeDescription tells what the key expects in place of the value that
// failed to decode.
func wrongTypeDescription(err yaml.Error) string {
	if typeErr, ok := errors.AsType[*yaml.TypeError](err); ok && typeErr.DstType != nil {
		if typeErr.DstType == reflect.TypeFor[UrlOrUrlArray]() {
			return "must be a string or a list"
		}

		//nolint:exhaustive // lists and mappings fail as UnexpectedNodeTypeError
		switch typeErr.DstType.Kind() {
		case reflect.Bool:
			return "must be true or false"
		case reflect.String:
			return mustBeString
		}
	}

	if nodeErr, ok := errors.AsType[*yaml.UnexpectedNodeTypeError](err); ok {
		//nolint:exhaustive // the decoder only expects these two
		switch nodeErr.Expected {
		case ast.SequenceType:
			return "must be a list"
		case ast.MappingType:
			return "must be a mapping"
		}
	}

	return wrongTypeGeneric
}

// sharedValue reports whether tok is inside an anchored value or the value of
// a merge key. The decoder also reaches those through aliases and merges, so
// the type it expected there can belong to another key than the one the error
// is reported on.
func sharedValue(node ast.Node, tok *token.Token, shared bool) bool {
	if node == nil || tok == nil {
		return false
	}

	if node.GetToken() == tok {
		return shared
	}

	switch n := node.(type) {
	case *ast.DocumentNode:
		return sharedValue(n.Body, tok, shared)
	case *ast.AnchorNode:
		return sharedValue(n.Value, tok, true)
	case *ast.TagNode:
		return sharedValue(n.Value, tok, shared)
	case *ast.SequenceNode:
		for _, value := range n.Values {
			if sharedValue(value, tok, shared) {
				return true
			}
		}
	case ast.MapNode:
		iter := n.MapRange()
		for iter.Next() {
			if sharedValue(iter.Value(), tok, shared || iter.Key().IsMergeKey()) {
				return true
			}
		}
	}

	return false
}

// dependsOnWrongType reports whether err comes from a rule that reads a
// sibling field, such as required_if, and that field had the wrong type.
func dependsOnWrongType(err validator.FieldError, key string, doc any, wrongTypes *wrongTypeFinder) bool {
	params := strings.Fields(err.Param())

	var fields []string

	switch err.Tag() {
	case "required_if", "required_unless", "excluded_if", "excluded_unless":
		// Field and value pairs.
		for i := 0; i < len(params); i += 2 {
			fields = append(fields, params[i])
		}
	case "required_with", "required_with_all", "required_without", "required_without_all",
		"excluded_with", "excluded_with_all", "excluded_without", "excluded_without_all":
		fields = params
	default:
		return false
	}

	// Find the struct holding the field, skipping the root type name and the
	// field itself.
	parent := elemType(reflect.TypeOf(doc))
	names := strings.Split(err.StructNamespace(), ".")

	for _, name := range names[1 : len(names)-1] {
		field, ok := parent.FieldByName(strings.SplitN(name, "[", 2)[0])
		if !ok {
			return false
		}

		parent = elemType(field.Type)
	}

	prefix := ""
	if i := strings.LastIndex(key, "."); i >= 0 {
		prefix = key[:i+1]
	}

	for _, name := range fields {
		field, ok := parent.FieldByName(name)
		if !ok {
			continue
		}

		yamlName, _, _ := strings.Cut(field.Tag.Get("yaml"), ",")
		if wrongTypes.covers(prefix + yamlName) {
			return true
		}
	}

	return false
}

// elemType returns the struct type behind pointers, slices and maps.
func elemType(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Map {
		t = t.Elem()
	}

	return t
}

var errDecodePanic = errors.New("YAML decoding failed")

// aliasCheckBytes bounds the bytes the alias checks of decode read.
const aliasCheckBytes = 16 << 20

// decodeRetryBytes bounds the bytes decode reads across its retries.
const decodeRetryBytes = 1 << 20

// decodeNode decodes node into v.
func decodeNode(node ast.Node, v any) (err error) {
	// go-yaml can panic on malformed input, including a tagged mapping decoded
	// into a slice. Keep recovery at the decoder boundary so callers receive a
	// validation error without hiding panics in our validation code.
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("%w: %v", errDecodePanic, recovered)
		}
	}()

	d := yaml.NewDecoder(bytes.NewReader(nil), yaml.DisallowUnknownField(), yaml.AllowDuplicateMapKey())

	//nolint:wrapcheck // decode matches the go-yaml error types
	return d.DecodeFromNode(node, v)
}

// decodeError builds the error for a decode failure at tok. key is the path
// of the offending value, or empty when it could not be found in the AST.
func decodeError(file *ast.File, key string, tok *token.Token, description string) ValidationError {
	line, column := 0, 0
	if tok != nil && tok.Position != nil {
		line, column = tok.Position.Line, tok.Position.Column
	}

	if key == "" {
		key = findKeyAtLine(file.Docs[0].Body, line, "")
	}

	if keyLine, keyColumn := getPositionInFile(key, file); key != "" && keyLine != 0 {
		line, column = keyLine, keyColumn
	}

	return ValidationError{
		Key:         key,
		Description: description,
		Line:        line,
		Column:      column,
	}
}

// dropNode finds the node starting at tok and returns its key path. A mapping
// entry is removed when isKey is set and tok is its key; otherwise the value
// is replaced with null. The returned token is the one of the removed key or
// value, nil when the tree did not change.
func dropNode(node ast.Node, tok *token.Token, isKey bool) (string, *token.Token) {
	if tok == nil {
		return "", nil
	}

	return dropIn(node, node, tok, isKey, "")
}

func dropIn(root, node ast.Node, tok *token.Token, isKey bool, prefix string) (string, *token.Token) {
	switch n := node.(type) {
	case *ast.DocumentNode:
		return dropValue(root, &n.Body, tok, isKey, prefix)
	case *ast.MappingNode:
		for i, mv := range n.Values {
			if isKey && mv.Key.GetToken() == tok {
				keepAnchors(root, mv)

				n.Values = slices.Delete(n.Values, i, i+1)

				return entryKey(prefix, mv), tok
			}

			if key, dropped := dropIn(root, mv, tok, isKey, prefix); key != "" {
				return key, dropped
			}
		}
	case *ast.MappingValueNode:
		key := entryKey(prefix, n)

		if isKey && n.Key.GetToken() == tok {
			// A lone entry has no MappingNode to remove it from.
			return key, nil
		}

		return dropValue(root, &n.Value, tok, isKey, key)
	case *ast.SequenceNode:
		for i := range n.Values {
			key := fmt.Sprintf("%s[%d]", prefix, i)

			if key, dropped := dropValue(root, &n.Values[i], tok, isKey, key); key != "" {
				return key, dropped
			}
		}
	case *ast.TagNode:
		return dropValue(root, &n.Value, tok, isKey, prefix)
	case *ast.AnchorNode:
		return dropValue(root, &n.Value, tok, isKey, prefix)
	}

	return "", nil
}

// dropValue drops the value at slot, whose path is key, or what tok starts
// inside it. A wrong merge value takes the whole mapping that merges it along.
// An empty mapping replaces it, since the decoder can't merge null or reach it
// through an alias.
func dropValue(root ast.Node, slot *ast.Node, tok *token.Token, isKey bool, key string) (string, *token.Token) {
	if !isKey && *slot != nil && (*slot).GetToken() == tok {
		return key, nullify(root, slot)
	}

	path, dropped := dropIn(root, *slot, tok, isKey, key)
	// The path stays the same past the anchor or tag of a mapping.
	if _, isMapping := (*slot).(ast.MapNode); isMapping && !isKey && isMergeValue(path, key) {
		dropped = nullify(root, slot)
		*slot = ast.Mapping(dropped, true)
	}

	return path, dropped
}

// isMergeValue reports whether path is the value of a merge key in the mapping
// at key, or an item of the list it merges.
func isMergeValue(path, key string) bool {
	rest, ok := strings.CutPrefix(path, joinKey(key, "<<"))

	return ok && (rest == "" || rest[0] == '[' && strings.HasSuffix(rest, "]") && !strings.Contains(rest, "."))
}

func entryKey(prefix string, mv *ast.MappingValueNode) string {
	tok := mv.Key.GetToken()
	if tok == nil {
		return prefix
	}

	if prefix == "" {
		return tok.Value
	}

	return prefix + "." + tok.Value
}

// nullify replaces *node with null and returns the token of the old value. It
// returns nil when *node is already null, so decoding cannot loop on the same
// value.
func nullify(root ast.Node, node *ast.Node) *token.Token {
	if _, ok := (*node).(*ast.NullNode); ok {
		return nil
	}

	tok := (*node).GetToken()

	keepAnchors(root, *node)

	*node = ast.Null(token.New("null", "null", tok.Position))

	return tok
}

// keepAnchors keeps the aliases under root that point to an anchor defined in
// removed resolvable once removed is gone from the tree. Each such anchor
// trades places with the first alias to it, so later aliases still point to
// it and the decoder still reuses the anchor's decoded value, while the tree
// keeps its size.
func keepAnchors(root, removed ast.Node) {
	if len(ast.Filter(ast.AnchorType, removed)) == 0 {
		return
	}

	r := &anchorMover{
		removed: removed,
		current: map[string]*ast.AnchorNode{},
		slots:   map[*ast.AnchorNode]*ast.Node{},
		placed:  map[*ast.AnchorNode]bool{},
	}
	r.walk(&root, false)
}

// anchorMover walks the tree in document order, so each alias resolves to the
// closest anchor of that name before it, as in the decoder.
type anchorMover struct {
	removed ast.Node
	current map[string]*ast.AnchorNode
	// slots holds where each anchor inside removed sits in the tree, and
	// placed the anchors already met at a position that stays.
	slots  map[*ast.AnchorNode]*ast.Node
	placed map[*ast.AnchorNode]bool
}

func (r *anchorMover) walk(node *ast.Node, inRemoved bool) {
	if *node == nil {
		return
	}

	inRemoved = inRemoved || *node == r.removed

	switch n := (*node).(type) {
	case *ast.DocumentNode:
		r.walk(&n.Body, inRemoved)
	case *ast.MappingNode:
		for _, mv := range n.Values {
			r.walkEntry(mv, inRemoved)
		}
	case *ast.MappingValueNode:
		r.walkEntry(n, inRemoved)
	case *ast.SequenceNode:
		for i := range n.Values {
			r.walk(&n.Values[i], inRemoved)
		}
	case *ast.TagNode:
		r.walk(&n.Value, inRemoved)
	case *ast.AnchorNode:
		r.walk(&n.Value, inRemoved)

		if inRemoved {
			r.slots[n] = node
		} else {
			r.placed[n] = true
		}

		r.current[n.Name.GetToken().Value] = n
	case *ast.AliasNode:
		if inRemoved {
			return
		}

		a := r.current[n.Value.GetToken().Value]

		slot, ok := r.slots[a]
		if !ok || r.placed[a] {
			return
		}

		// The anchor takes the alias's place and the alias the anchor's,
		// inside the removed value or inside an anchor moved later.
		*node, *slot = a, n

		r.walk(node, false)
	}
}

func (r *anchorMover) walkEntry(mv *ast.MappingValueNode, inRemoved bool) {
	if mv == r.removed {
		inRemoved = true
	}

	// Aliases used as keys fail to decode on their own, so keys stay as they
	// are.
	r.walk(&mv.Value, inRemoved)
}

func toURL(file string) (*url.URL, error) {
	if _, u := urlutil.IsValidURL(file); u != nil {
		return u, nil
	}

	if path, err := filepath.Abs(file); err == nil {
		return &url.URL{Scheme: "file", Path: path}, nil
	} else {
		return nil, fmt.Errorf("getting absolute path for %q: %w", file, err)
	}
}

// secondDocumentError reports the second YAML document at the line where
// it starts: its "---" marker, or the line after the "..." marker ending
// the first one.
func secondDocumentError(first, second *ast.DocumentNode) ValidationError {
	verr := newValidationError("", "multiple YAML documents in one file are not supported")

	tok := second.Start
	if tok == nil && first.End != nil {
		tok = first.End.Next
	}

	if tok != nil && tok.Position != nil {
		verr.Line, verr.Column = tok.Position.Line, tok.Position.Column
	}

	return verr
}
