package publiccode

import (
	"encoding/json"
	"errors"
	"net/url"
	"reflect"

	yaml "github.com/goccy/go-yaml"
)

type URL url.URL //nolint:recvcheck // String must use value receiver to implement fmt.Stringer on URL

// UnmarshalYAML implements the yaml.Unmarshaler interface for URLs.
func (u *URL) UnmarshalYAML(unmarshal func(any) error) error {
	var s string
	if err := unmarshal(&s); err != nil {
		return err
	}

	urlp, err := url.Parse(s)
	if err != nil {
		// Keep the original scalar for field validation. Returning a decode error
		// loses its key and leaves required URL fields unset.
		*u = URL{Opaque: s}

		return nil //nolint:nilerr // malformed scalars are reported by field validation
	}

	*u = URL(*urlp)

	return nil
}

func (u *URL) MarshalYAML() (any, error) {
	return u.String(), nil
}

func (u *URL) MarshalJSON() ([]byte, error) {
	if u == nil {
		return []byte(`null`), nil
	}

	return json.Marshal(u.String())
}

func (u URL) String() string {
	return (*url.URL)(&u).String()
}

type UrlOrUrlArray []*URL

func (a *UrlOrUrlArray) UnmarshalYAML(unmarshal func(any) error) error {
	// Look at the value before decoding it as a list: goccy/go-yaml v1.19.2
	// panics when it decodes a tagged scalar such as "!!str https://..." into
	// a slice. The bug is reported upstream as goccy/go-yaml#735 and fixed by
	// goccy/go-yaml#862, which is not in a release yet.
	// TODO: decode the list form first again once go.mod requires a
	// goccy/go-yaml release that includes goccy/go-yaml#862.
	var raw any
	if err := unmarshal(&raw); err != nil {
		return err
	}

	if _, isList := raw.([]any); isList || raw == nil {
		var multi []*URL
		if err := unmarshal(&multi); err != nil {
			return err
		}

		*a = multi

		return nil
	}

	var single URL
	if err := unmarshal(&single); err != nil {
		// The value is neither a list nor a string: say that both work.
		if typeErr, ok := errors.AsType[*yaml.TypeError](err); ok {
			return &yaml.TypeError{
				DstType: reflect.TypeFor[UrlOrUrlArray](),
				SrcType: typeErr.SrcType,
				Token:   typeErr.Token,
			}
		}

		return err
	}

	*a = []*URL{&single}

	return nil
}
