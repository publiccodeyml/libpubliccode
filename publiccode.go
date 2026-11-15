package publiccode

// SupportedVersions lists the publiccode.yml versions this parser supports.
// The last entry is the latest minor version.
var SupportedVersions = []string{
	"0",
	"0.2", "0.2.0", "0.2.1", "0.2.2",
	"0.3", "0.3.0",
	"0.4", "0.4.0",
	"0.5.0", "0.5",
	"0.6.0", "0.6",
	"0.7.0", "0.7",
	"0.8.0", "0.8",
}

// PublicCode represents a decoded publiccode.yml document.
// [Parser.Parse] and [Parser.ParseStream] can return it alongside validation
// errors or warnings. Check their error result before using the document.
type PublicCode interface {
	Version() uint
	Url() *URL
	ToYAML() ([]byte, error)
}
