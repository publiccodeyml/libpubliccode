package publiccode

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
)

var urlCheckLanguages = []string{"en", "it", "de", "fr"}

// countingServer answers status on every path and counts the requests per
// path.
func countingServer(t *testing.T, status int) (*httptest.Server, func(path string) int) {
	t.Helper()

	var mu sync.Mutex

	requests := map[string]int{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests[r.URL.Path]++
		mu.Unlock()

		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)

	return srv, func(path string) int {
		mu.Lock()
		defer mu.Unlock()

		return requests[path]
	}
}

// v0PubliccodeWithLanguages returns a publiccode.yml whose description languages all
// name the same documentation, apiDocumentation and screenshot URLs.
func v0PubliccodeWithLanguages(base string, langs []string) string {
	var b strings.Builder

	b.WriteString("publiccodeYmlVersion: \"0.5\"\nname: Test\nurl: \"" + base + "/repo\"\n")
	b.WriteString("platforms: [web]\ndevelopmentStatus: stable\nsoftwareType: standalone/web\n")
	b.WriteString("legal: {license: MIT}\nmaintenance: {type: none}\n")
	b.WriteString("localisation: {localisationReady: true, availableLanguages: [en]}\n")
	b.WriteString("description:\n")

	for _, lang := range langs {
		b.WriteString("  " + lang + ":\n")
		b.WriteString("    shortDescription: A test software.\n")
		b.WriteString("    longDescription: " + strings.Repeat("A long description. ", 10) + "\n")
		b.WriteString("    features: [one]\n")
		b.WriteString("    documentation: \"" + base + "/docs\"\n")
		// Not /api: go-vcsurl requests that path to detect Gitea.
		b.WriteString("    apiDocumentation: \"" + base + "/api-docs\"\n")
		b.WriteString("    screenshots: [\"" + base + "/shot.png\"]\n")
	}

	return b.String()
}

func checkOneRequestPerURL(t *testing.T, requests func(string) int, status int, err error) {
	t.Helper()

	for _, path := range []string{"/docs", "/api-docs", "/shot.png"} {
		if n := requests(path); n != 1 {
			t.Errorf("%s requested %d times, want 1", path, n)
		}
	}

	if status == http.StatusOK {
		return
	}

	// Each language still gets its own diagnostic.
	for _, lang := range urlCheckLanguages {
		for _, key := range []string{"documentation", "apiDocumentation", "screenshots[0]"} {
			key = "description." + lang + "." + key
			if err == nil || !strings.Contains(err.Error(), key+":") {
				t.Errorf("no diagnostic for %s in %v", key, err)
			}
		}
	}
}

func TestParseChecksEachURLOnce(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusNotFound} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			srv, requests := countingServer(t, status)

			p, err := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true, BaseURL: "file:///tmp"})
			if err != nil {
				t.Fatal(err)
			}

			_, err = p.ParseStream(strings.NewReader(v0PubliccodeWithLanguages(srv.URL, urlCheckLanguages)))

			checkOneRequestPerURL(t, requests, status, err)
		})
	}
}

func TestValidateFieldsV1ChecksEachURLOnce(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusNotFound} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			srv, requests := countingServer(t, status)

			p, err := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true})
			if err != nil {
				t.Fatal(err)
			}

			docs, _ := url.Parse(srv.URL + "/docs")
			apiDocs, _ := url.Parse(srv.URL + "/api-docs")

			v1 := &PublicCodeV1{Description: map[string]DescV1{}}
			for _, lang := range urlCheckLanguages {
				v1.Description[lang] = DescV1{
					Documentation:    (*URL)(docs),
					APIDocumentation: (*URL)(apiDocs),
					Screenshots:      []string{srv.URL + "/shot.png"},
				}
			}

			err = validateFieldsV1(t.Context(), v1, p, nil, true, &url.URL{Scheme: "file", Path: "/tmp"})

			checkOneRequestPerURL(t, requests, status, err)
		})
	}
}

func TestParseChecksURLsAgainOnTheNextParse(t *testing.T) {
	srv, requests := countingServer(t, http.StatusOK)

	p, err := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true, BaseURL: "file:///tmp"})
	if err != nil {
		t.Fatal(err)
	}

	content := v0PubliccodeWithLanguages(srv.URL, []string{"en", "it"})

	for range 2 {
		_, _ = p.ParseStream(strings.NewReader(content))
	}

	if n := requests("/docs"); n != 2 {
		t.Errorf("/docs requested %d times in two parses, want 2", n)
	}
}

func TestParseChecksLargeFilesWithoutDownloadingThem(t *testing.T) {
	const size = 25 << 20

	var mu sync.Mutex

	sent := map[string]int{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/docs", "/shot.png":
			w.Header().Set("Content-Length", strconv.Itoa(size))
		case "/api-docs":
			// No Content-Length: the size is only known by reading.
		default:
			return
		}

		chunk := make([]byte, 32<<10)

		for written := 0; written < size; {
			n, err := w.Write(chunk)
			written += n

			mu.Lock()
			sent[r.URL.Path] += n
			mu.Unlock()

			if err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)

	p, err := NewParser(ParserConfig{AllowNetworkToPrivateHosts: true, BaseURL: "file:///tmp"})
	if err != nil {
		t.Fatal(err)
	}

	_, err = p.ParseStream(strings.NewReader(v0PubliccodeWithLanguages(srv.URL, []string{"en"})))

	for _, key := range []string{"documentation", "apiDocumentation", "screenshots[0]"} {
		if err != nil && strings.Contains(err.Error(), "description.en."+key+":") {
			t.Errorf("diagnostic for %s: %v", key, err)
		}
	}

	srv.Close()

	mu.Lock()
	defer mu.Unlock()

	for _, path := range []string{"/docs", "/api-docs", "/shot.png"} {
		if sent[path] >= size {
			t.Errorf("%s sent all %d bytes, want the check to stop at the status", path, sent[path])
		}
	}
}
