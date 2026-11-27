package publiccode

import (
	"encoding/json"
	"net/url"
	"slices"
	"testing"

	"github.com/goccy/go-yaml"
)

func TestURLMarshalJSONNil(t *testing.T) {
	var u *URL
	b, err := u.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "null" {
		t.Errorf("expected null, got %s", b)
	}
}

func TestURLMarshalJSONNonNil(t *testing.T) {
	raw, _ := url.Parse("https://example.com/foo")
	u := (*URL)(raw)
	b, err := u.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}

	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	if s != "https://example.com/foo" {
		t.Errorf("unexpected: %q", s)
	}
}

func TestURLUnmarshalYAMLError(t *testing.T) {
	var u URL
	// Pass an unmarshal function that always returns an error.
	err := u.UnmarshalYAML(func(v any) error {
		return &url.Error{Op: "unmarshal", URL: "test", Err: url.EscapeError("forced error")}
	})
	if err == nil {
		t.Error("expected error from unmarshal, got nil")
	}
}

func TestUrlOrUrlArrayUnmarshalYAML(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want []string
	}{
		{"single string", `isBasedOn: "https://example.com/1"`, []string{"https://example.com/1"}},
		{"tagged single string", `isBasedOn: !!str "https://example.com/1"`, []string{"https://example.com/1"}},
		{"list", `isBasedOn: ["https://example.com/1", "https://example.com/2"]`, []string{"https://example.com/1", "https://example.com/2"}},
		{"tagged list items", `isBasedOn: [!!str "https://example.com/1"]`, []string{"https://example.com/1"}},
		{"tagged list", `isBasedOn: !!seq ["https://example.com/1"]`, []string{"https://example.com/1"}},
		{"null", `isBasedOn: null`, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var v struct {
				IsBasedOn UrlOrUrlArray `yaml:"isBasedOn"`
			}
			if err := yaml.Unmarshal([]byte(tt.yaml), &v); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			got := make([]string, 0, len(v.IsBasedOn))
			for _, u := range v.IsBasedOn {
				got = append(got, u.String())
			}

			if len(tt.want) == 0 && len(got) == 0 {
				return
			}

			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestUrlOrUrlArrayUnmarshalYAMLMapping(t *testing.T) {
	var v struct {
		IsBasedOn UrlOrUrlArray `yaml:"isBasedOn"`
	}
	if err := yaml.Unmarshal([]byte("isBasedOn:\n  foo: bar\n"), &v); err == nil {
		t.Errorf("expected an error for a mapping, got %v", v.IsBasedOn)
	}
}

func TestURLUnmarshalYAMLBadURLString(t *testing.T) {
	var u URL
	// Unmarshal succeeds but returns a string that url.Parse cannot parse.
	err := u.UnmarshalYAML(func(v any) error {
		if s, ok := v.(*string); ok {
			*s = "://missing-scheme"

			return nil
		}

		return nil
	})
	if err != nil {
		t.Fatalf("unexpected decode error: %v", err)
	}
	if got := u.String(); got != "://missing-scheme" {
		t.Errorf("malformed scalar changed: %q", got)
	}
}

func TestUrlOrUrlArrayUnmarshalYAMLBothFail(t *testing.T) {
	var a UrlOrUrlArray
	err := a.UnmarshalYAML(func(v any) error {
		return &url.Error{Op: "unmarshal", URL: "test", Err: url.EscapeError("always fails")}
	})
	if err == nil {
		t.Error("expected error, got nil")
	}
}
