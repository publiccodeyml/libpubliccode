package validators

import (
	"testing"
)

func TestIsOrganisationURI(t *testing.T) {
	v := New()

	tests := []struct {
		value  string
		expect bool
	}{
		{"", false},
		{"1", false},
		{"http", false},
		{"http:", false},
		{"http://", false},
		{"http://foobar.example", true},
		{"urn", false},
		{"urn:", false},
		{"urn:foobar", false},
		{"urn:foobar:baz", true},
		{"urn:x-italian-pa:no_such_ipa_code", false},
		{"urn:x-italian-pa:pcm", true},
		{"urn:x-italian-pa:PCM", true},
		{"urn:X-Italian-PA:pcm", true},
	}

	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			err := v.Var(tt.value, "organisation_uri")
			got := err == nil
			if got != tt.expect {
				t.Errorf("isOrganisationURI(%q) = %v, want %v", tt.value, got, tt.expect)
			}
		})
	}
}

func TestIsSupportsID(t *testing.T) {
	v := New()

	tests := []struct {
		value  string
		expect bool
	}{
		{"alias:gdpr", true},
		{"alias:nonexistent", false},
		{"urn:isbn:0451450523", true},
		{"URN:isbn:0451450523", true},
		{"urn:isbn", false},
		{"https://eur-lex.europa.eu/eli/reg/2016/679/oj", true},
		{"mailto:dpo@example.org", false},
		{"/relative/path", false},
		{"not a URI", false},
		{"", false},
	}

	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			err := v.Var(tt.value, "supports_id")
			got := err == nil
			if got != tt.expect {
				t.Errorf("isSupportsID(%q) = %v, want %v", tt.value, got, tt.expect)
			}
		})
	}
}
