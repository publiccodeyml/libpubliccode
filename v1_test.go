package publiccode

import (
	"testing"
)

func TestInvalidTestcasesV1(t *testing.T) {
	dirs := []string{
		"testdata/v1/invalid/",
		"testdata/v1/invalid_valid_in_v0/",
		"testdata/v1/invalid_valid_with_warnings_in_v0/",
	}

	// publiccodeYmlVersion is on the first line, unless a leading comment pushes it down.
	versionLines := map[string]int{
		"testdata/v1/invalid_valid_in_v0/valid.yml":                    4,
		"testdata/v1/invalid_valid_in_v0/valid_with_major_version.yml": 2,
	}

	for _, dir := range dirs {
		testFiles := fixtureFiles(t, dir+"*yml")

		for _, file := range testFiles {
			t.Run(file, func(t *testing.T) {
				line, ok := versionLines[file]
				if !ok {
					line = 1
				}

				expected := ValidationResults{
					ValidationError{
						File:        "",
						Key:         "publiccodeYmlVersion",
						Description: "unsupported version: '1'. Supported versions: 0, 0.2, 0.2.0, 0.2.1, 0.2.2, 0.3, 0.3.0, 0.4, 0.4.0, 0.5.0, 0.5, 0.6.0, 0.6, 0.7.0, 0.7, 0.8.0, 0.8",
						Line:        line,
						Column:      1,
					},
				}

				err := parseNoNetwork(file)
				checkParseErrors(t, err, testType{file, expected})
			})
		}
	}
}
