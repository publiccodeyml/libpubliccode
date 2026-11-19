package publiccode

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// errReader always returns an error when Read is called.
type errReader struct{}

func (e errReader) Read(_ []byte) (int, error) {
	return 0, errors.New("read error")
}

func TestNewParserBaseURL(t *testing.T) {
	p, err := NewParser(ParserConfig{BaseURL: "https://example.com"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if p.baseURL == nil {
		t.Error("expected baseURL to be set")
	}
	if p.baseURL.Host != "example.com" {
		t.Errorf("unexpected host: %s", p.baseURL.Host)
	}
}

func TestNewParserDisableExternalChecksImpliesDisableNetwork(t *testing.T) {
	p, err := NewParser(ParserConfig{DisableExternalChecks: true})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !p.disableNetwork {
		t.Error("expected disableNetwork to be true when DisableExternalChecks is true")
	}
}

func TestParseNonexistentFile(t *testing.T) {
	p, _ := NewParser(ParserConfig{DisableNetwork: true})
	_, err := p.Parse("/nonexistent/path/file.yml")
	if err == nil {
		t.Error("expected error for nonexistent file")
	}
	if !strings.Contains(err.Error(), "can't open file") {
		t.Errorf("unexpected error message: %v", err)
	}
}

func TestParseHTTPError(t *testing.T) {
	p, _ := NewParser(ParserConfig{DisableNetwork: true})
	// Port 1 is not listening, so this should fail with a connection error.
	_, err := p.Parse("http://localhost:1/publiccode.yml")
	if err == nil {
		t.Error("expected error for unreachable HTTP server")
	}
	if !strings.Contains(err.Error(), "can't GET") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestParseStreamInvalidUTF8(t *testing.T) {
	p, _ := NewParser(ParserConfig{DisableNetwork: true})
	// Invalid UTF-8 bytes.
	invalid := []byte{0xff, 0xfe, 0x00}
	_, err := p.ParseStream(bytes.NewReader(invalid))
	if err == nil {
		t.Fatal("expected error for invalid UTF-8")
	}
	if !strings.Contains(err.Error(), "Invalid UTF-8") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestParseStreamMultiDoc(t *testing.T) {
	p, _ := NewParser(ParserConfig{DisableNetwork: true})
	yaml := "---\na: 1\n---\nb: 2\n"
	_, err := p.ParseStream(strings.NewReader(yaml))
	if err == nil {
		t.Fatal("expected error for multi-doc YAML")
	}
	if !strings.Contains(err.Error(), "multiple YAML documents") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestParseStreamEmptyYAML(t *testing.T) {
	p, _ := NewParser(ParserConfig{DisableNetwork: true})
	_, err := p.ParseStream(strings.NewReader(""))
	if err == nil {
		t.Fatal("expected error for empty YAML")
	}
	if !strings.Contains(err.Error(), "publiccodeYmlVersion") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestParseStreamVersionNotString(t *testing.T) {
	p, _ := NewParser(ParserConfig{DisableNetwork: true})
	yaml := "publiccodeYmlVersion: 123\n"
	_, err := p.ParseStream(strings.NewReader(yaml))
	if err == nil {
		t.Fatal("expected error for non-string version")
	}
	if !strings.Contains(err.Error(), "publiccodeYmlVersion") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestParseStreamUnsupportedVersion(t *testing.T) {
	p, _ := NewParser(ParserConfig{DisableNetwork: true})
	yaml := "publiccodeYmlVersion: \"99.99\"\n"
	_, err := p.ParseStream(strings.NewReader(yaml))
	if err == nil {
		t.Fatal("expected error for unsupported version")
	}
	if !strings.Contains(err.Error(), "unsupported version") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestParseStreamSyntaxError(t *testing.T) {
	p, _ := NewParser(ParserConfig{DisableNetwork: true})
	// Malformed YAML.
	yaml := "key: [\n"
	_, err := p.ParseStream(strings.NewReader(yaml))
	if err == nil {
		t.Fatal("expected error for malformed YAML")
	}
}

func TestParseStreamReaderError(t *testing.T) {
	p, _ := NewParser(ParserConfig{DisableNetwork: true})
	_, err := p.ParseStream(errReader{})
	if err == nil {
		t.Fatal("expected error from reader failure")
	}
	if !strings.Contains(err.Error(), "Can't read the stream") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestParseStreamMissingVersion(t *testing.T) {
	p, _ := NewParser(ParserConfig{DisableNetwork: true})
	// Valid YAML but no publiccodeYmlVersion key.
	yaml := "name: test\n"
	_, err := p.ParseStream(strings.NewReader(yaml))
	if err == nil {
		t.Fatal("expected error for missing publiccodeYmlVersion")
	}
	if !strings.Contains(err.Error(), "publiccodeYmlVersion") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestParseStreamWithBaseURL(t *testing.T) {
	// The logo is a relative path that only exists under BaseURL, not in the
	// working directory the parser would fall back to without it.
	content, err := os.ReadFile("testdata/v0/valid/image_formats.yml")
	if err != nil {
		t.Fatal(err)
	}

	p, err := NewParser(ParserConfig{
		BaseURL:        "testdata/v0/valid/",
		DisableNetwork: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := p.ParseStream(bytes.NewReader(content)); err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestParseStreamNetworkURLUnknownVCS(t *testing.T) {
	// An unknown VCS host has no raw root, but the parser still checks
	// whether the repository URL is reachable and is a code repository.
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	p, err := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true})
	if err != nil {
		t.Fatal(err)
	}

	yaml := "publiccodeYmlVersion: \"0\"\nurl: \"" + srv.URL + "/org/repo.git\"\n"
	_, err = p.ParseStream(strings.NewReader(yaml))

	var results ValidationResults
	if !errors.As(err, &results) {
		t.Fatalf("expected ValidationResults, got %v", err)
	}

	// Both URL checks must run even though the raw root is unknown.
	var urlErrors []ValidationError
	for _, r := range results {
		var e ValidationError
		if errors.As(r, &e) && e.Key == "url" {
			urlErrors = append(urlErrors, e)
		}
	}

	if len(urlErrors) != 2 {
		t.Fatalf("expected two url errors, got %v", urlErrors)
	}
	if !strings.Contains(urlErrors[0].Description, "not reachable: not found") {
		t.Errorf("unexpected reachability error: %s", urlErrors[0].Description)
	}
	if urlErrors[1].Description != "is not a valid code repository" {
		t.Errorf("unexpected repository error: %s", urlErrors[1].Description)
	}
	for _, e := range urlErrors {
		if e.Line != 2 || e.Column != 1 {
			t.Errorf("url error at %d:%d, want 2:1", e.Line, e.Column)
		}
	}
}

func TestParseHTTPServer(t *testing.T) {
	content, err := os.ReadFile("testdata/v0/valid/valid.yml")
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/yaml")
		_, _ = w.Write(content)
	}))
	defer srv.Close()

	// The fetch itself goes to a loopback address, so allow private hosts.
	p, err := NewParser(ParserConfig{DisableNetwork: true, AllowNetworkToPrivateHosts: true})
	if err != nil {
		t.Fatal(err)
	}

	pc, err := p.Parse(srv.URL + "/publiccode.yml")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pc == nil || pc.Version() != 0 {
		t.Errorf("unexpected result: %#v", pc)
	}
}

// Checks on description walk a map, so this needs several languages and
// several parses to catch an order that changes from one run to the next.
func TestParseStreamDiagnosticsOrderAcrossLanguages(t *testing.T) {
	const longDescription = `
      This is a long description for the test software, used to check the
      order of the diagnostics. It needs to be at least 150 characters long
      to pass the validation of the parser, so here is some more text.`

	var yaml strings.Builder

	yaml.WriteString(`publiccodeYmlVersion: "0"
name: Test
url: "https://github.com/italia/developers.italia.it.git"
platforms:
  - web
developmentStatus: stable
softwareType: "standalone/web"
description:
`)

	for _, lang := range []string{"it", "en", "de"} {
		yaml.WriteString("  " + lang + ":\n")
		yaml.WriteString("    longDescription: >" + longDescription + "\n")
		yaml.WriteString("    features: [a]\n")
		yaml.WriteString("    screenshots: [/" + lang + ".png]\n")
	}

	yaml.WriteString(`legal:
  license: MIT
maintenance:
  type: none
localisation:
  localisationReady: true
  availableLanguages:
    - en
`)

	p, err := NewParser(ParserConfig{DisableNetwork: true})
	if err != nil {
		t.Fatalf("NewParser: %v", err)
	}

	var first string

	for range 20 {
		_, err := p.ParseStream(strings.NewReader(yaml.String()))
		if err == nil {
			t.Fatal("expected validation errors")
		}

		if first == "" {
			first = err.Error()

			continue
		}

		if err.Error() != first {
			t.Fatalf("diagnostics order changed between parses:\n%s\n- then:\n%s", first, err.Error())
		}
	}

	for _, lang := range []string{"it", "en", "de"} {
		for _, key := range []string{"shortDescription", "screenshots[0]"} {
			if !strings.Contains(first, "description."+lang+"."+key) {
				t.Errorf("missing diagnostic for description.%s.%s in:\n%s", lang, key, first)
			}
		}
	}
}

func TestParseStreamVersion06(t *testing.T) {
	data, err := os.ReadFile("testdata/v0/valid/no-network/standard_minimal_example.yml")
	if err != nil {
		t.Fatal(err)
	}

	for _, version := range []string{"0.6", "0.6.0"} {
		t.Run(version, func(t *testing.T) {
			p, err := NewParser(ParserConfig{DisableNetwork: true})
			if err != nil {
				t.Fatal(err)
			}

			input := strings.Replace(string(data), `publiccodeYmlVersion: "0"`, `publiccodeYmlVersion: "`+version+`"`, 1)
			pc, err := p.ParseStream(strings.NewReader(input))
			if pc == nil {
				t.Fatal("expected a parsed document")
			}
			expected := ValidationResults{
				ValidationWarning{Key: "publiccodeYmlVersion", Description: "v" + version + " is not the latest version, use '0'. Parsing this file as v0.8.", Line: 1, Column: 1},
			}
			if !reflect.DeepEqual(err, expected) {
				t.Fatalf("unexpected diagnostics: got %#v, want %#v", err, expected)
			}
		})
	}
}

func TestParseStreamNewSupportedVersion(t *testing.T) {
	original := SupportedVersions
	t.Cleanup(func() { SupportedVersions = original })
	SupportedVersions = append(append([]string(nil), SupportedVersions...), "0.9.0", "0.90", "0.9")

	data, err := os.ReadFile("testdata/v0/valid/no-network/standard_minimal_example.yml")
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		version string
		warning bool
	}{
		{"0", false},
		{"0.9", false},
		{"0.9.0", false},
		{"0.8", true},
		{"0.90", true},
	} {
		t.Run(tc.version, func(t *testing.T) {
			p, err := NewParser(ParserConfig{DisableNetwork: true})
			if err != nil {
				t.Fatal(err)
			}
			input := strings.Replace(string(data), `publiccodeYmlVersion: "0"`, `publiccodeYmlVersion: "`+tc.version+`"`, 1)
			pc, err := p.ParseStream(strings.NewReader(input))
			if pc == nil {
				t.Fatal("expected a parsed document")
			}
			if !tc.warning {
				if err != nil {
					t.Fatalf("unexpected diagnostics: %v", err)
				}

				return
			}
			expected := ValidationResults{
				ValidationWarning{Key: "publiccodeYmlVersion", Description: "v" + tc.version + " is not the latest version, use '0'. Parsing this file as v0.9.", Line: 1, Column: 1},
			}
			if !reflect.DeepEqual(err, expected) {
				t.Fatalf("unexpected diagnostics: got %#v, want %#v", err, expected)
			}
		})
	}
}

func TestParseUTF8ByteOrderMark(t *testing.T) {
	p, err := NewParser(ParserConfig{DisableExternalChecks: true})
	if err != nil {
		t.Fatal(err)
	}

	src := "testdata/v0/valid/valid.yml"
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}

	want, err := p.ParseStream(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("parsing without byte order mark: %v", err)
	}

	bom := append([]byte("\xef\xbb\xbf"), data...)

	got, err := p.ParseStream(bytes.NewReader(bom))
	if err != nil {
		t.Fatalf("ParseStream with byte order mark: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Error("ParseStream with byte order mark returned a different model")
	}

	file := filepath.Join(t.TempDir(), "publiccode.yml")
	//nolint:gosec // The destination is a fixed filename under t.TempDir().
	if err := os.WriteFile(file, bom, 0o600); err != nil {
		t.Fatal(err)
	}

	got, err = p.Parse(file)
	if err != nil {
		t.Fatalf("Parse with byte order mark: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Error("Parse with byte order mark returned a different model")
	}
}

func TestParseStreamKeepsByteOrderMarkInValues(t *testing.T) {
	p, err := NewParser(ParserConfig{DisableExternalChecks: true})
	if err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile("testdata/v0/valid/valid.yml")
	if err != nil {
		t.Fatal(err)
	}
	data = bytes.Replace(data, []byte("name: Medusa"), []byte("name: \"\ufeffMedusa\""), 1)

	pc, err := p.ParseStream(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	v0, ok := pc.(PublicCodeV0)
	if !ok {
		t.Fatalf("model type = %T, want PublicCodeV0", pc)
	}
	if name := v0.Name; name != "\ufeffMedusa" {
		t.Errorf("name = %q, want %q", name, "\ufeffMedusa")
	}
}

// go-vcsurl can't map every forge to raw files. Parsing a stream with no
// base URL must still check every key and leave only relative paths
// unchecked.
func TestParseStreamURLWithUnknownRawRoot(t *testing.T) {
	data, err := os.ReadFile("testdata/v0/invalid/stubbed-network/url_unknown_raw_root.yml")
	if err != nil {
		t.Fatal(err)
	}

	const repo = "https://git.example.org/~owner/repo"

	p, err := NewParser(ParserConfig{})
	if err != nil {
		t.Fatal(err)
	}

	var requests []string

	p.client.Transport = roundTripperFunc(func(r *http.Request) (*http.Response, error) {
		requests = append(requests, r.URL.String())

		// Only the repository exists: the GitLab and Gitea probes of
		// go-vcsurl find nothing, so the raw root stays unknown.
		status := http.StatusNotFound
		if r.URL.String() == repo || strings.HasPrefix(r.URL.String(), repo+"/info/refs") {
			status = http.StatusOK
		}

		return &http.Response{
			StatusCode: status,
			Status:     http.StatusText(status),
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader("")),
			Request:    r,
		}, nil
	})

	pc, err := p.ParseStream(bytes.NewReader(data))
	if pc == nil {
		t.Fatal("expected a parsed document")
	}

	want := ValidationResults{
		ValidationError{Key: "developmentStatus", Description: "developmentStatus must be one of the following: \"concept\", \"development\", \"beta\", \"stable\" or \"obsolete\"", Line: 16, Column: 1},
		ValidationWarning{Key: "logo", Description: "'img/logo.svg' not checked: the raw files of the url repository can't be located, set a base URL to check relative paths", Line: 18, Column: 1},
		ValidationWarning{Key: "description.en-GB.screenshots[0]", Description: "'img/screen.png' not checked: the raw files of the url repository can't be located, set a base URL to check relative paths", Line: 42, Column: 9},
	}

	if !reflect.DeepEqual(err, want) {
		t.Fatalf("unexpected diagnostics:\n got %#v\nwant %#v", err, want)
	}

	for _, u := range requests {
		if strings.Contains(u, "img/") {
			t.Errorf("relative path fetched: %s", u)
		}
	}
}
