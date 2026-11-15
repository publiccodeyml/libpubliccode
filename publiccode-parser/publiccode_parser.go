// Publiccode-parser validates a publiccode.yml file from a local path or an
// HTTP(S) URL. It reports validation errors and warnings as text or, with
// -json, as a JSON list. Use -no-network to disable network checks or
// -no-external-checks to disable all external resource checks. Run with -help
// for the available flags.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"strings"

	publiccode "github.com/publiccodeyml/libpubliccode/v5"
)

var version, date = buildVersion()

// buildVersion returns the module version and the commit date recorded in the
// build information of the running binary.
func buildVersion() (string, string) {
	version, date := "devel", "(latest)"

	info, ok := debug.ReadBuildInfo()
	if !ok {
		return version, date
	}

	if info.Main.Version != "" {
		version = info.Main.Version
	}

	for _, setting := range info.Settings {
		if setting.Key == "vcs.time" {
			date = setting.Value
		}
	}

	return version, date
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("publiccode-parser", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprintf(flags.Output(), "Usage: %s [ OPTIONS ] publiccode.yml|URL\n", flags.Name())

		flags.PrintDefaults()
	}
	localBasePathPtr := flags.String(
		"path", "",
		"Use this local `dir` as base path when checking for files existence "+
			"instead of using the url key in publiccode.yml",
	)
	disableNetworkPtr := flags.Bool(
		"no-network", false,
		"Disables checks that require network connections (URL existence and oEmbed). This makes validation much faster.",
	)
	disableExternalChecksPtr := flags.Bool(
		"no-external-checks", false,
		"Disables ALL checks that reference external resources such as remote URLs or local file existence. "+
			"Implies --no-network",
	)
	timeoutPtr := flags.Duration(
		"timeout", 0,
		"Timeout for each HTTP request during external checks (e.g. 10s, 1m). "+
			"Defaults to 30s if not set. No effect with --no-network or --no-external-checks.",
	)
	warningsAsErrorsPtr := flags.Bool(
		"warnings-as-errors", false,
		"Exit with status 1 on validation warnings as well as errors.",
	)
	jsonOutputPtr := flags.Bool("json", false, "Output the validation errors as a JSON list.")
	helpPtr := flags.Bool("help", false, "Display command line usage.")
	versionPtr := flags.Bool("version", false, "Display current software version.")

	if err := flags.Parse(args); err != nil {
		return 2
	}

	if *versionPtr {
		fmt.Fprintln(stdout, version, date)

		return 0
	}

	if *helpPtr {
		flags.SetOutput(stdout)
		flags.Usage()

		return 0
	}

	if flags.NArg() < 1 {
		flags.Usage()

		return 2
	}

	// The flag package stops parsing at the first file name, so a flag written
	// after it lands here too and would otherwise be ignored without notice.
	if flags.NArg() > 1 {
		fmt.Fprintf(stderr, "unexpected arguments after %s: %s\n", flags.Arg(0), strings.Join(flags.Args()[1:], " "))
		flags.Usage()

		return 2
	}

	config := publiccode.ParserConfig{BaseURL: *localBasePathPtr}
	config.DisableNetwork = *disableNetworkPtr
	config.DisableExternalChecks = *disableExternalChecksPtr
	config.Timeout = *timeoutPtr

	p, err := publiccode.NewParser(config)
	if err != nil {
		fmt.Fprintf(stderr, "Error creating Parser: %s\n", err.Error())

		return 1
	}

	_, parseErr := p.Parse(flags.Arg(0))

	if *jsonOutputPtr {
		code := reportJSON(parseErr, stdout, stderr)
		if code == 0 && *warningsAsErrorsPtr && hasValidationWarnings(parseErr) {
			return 1
		}

		return code
	}

	if parseErr != nil {
		fmt.Fprintln(stdout, parseErr)
	}

	if hasValidationErrors(parseErr) || (*warningsAsErrorsPtr && hasValidationWarnings(parseErr)) {
		return 1
	}

	return 0
}

func reportJSON(parseErr error, stdout, stderr io.Writer) int {
	if parseErr == nil {
		fmt.Fprintln(stdout, "[]")

		return 0
	}

	// Failures that are not validation results, such as an unreadable file, carry
	// unexported fields only and would marshal to an empty JSON object.
	var results publiccode.ValidationResults
	if !errors.As(parseErr, &results) {
		results = publiccode.ValidationResults{publiccode.ValidationError{Description: parseErr.Error()}}
	}

	out, jsonerr := json.MarshalIndent(results, "", "    ")
	if jsonerr != nil {
		fmt.Fprintf(stderr, "Error encoding JSON\n")

		return 1
	}

	fmt.Fprintln(stdout, string(out))

	if hasValidationErrors(parseErr) {
		return 1
	}

	return 0
}

func hasValidationErrors(results error) bool {
	if results == nil {
		return false
	}

	if vr, ok := errors.AsType[publiccode.ValidationResults](results); ok {
		return vr.HasErrors()
	}

	return true
}

func hasValidationWarnings(results error) bool {
	if vr, ok := errors.AsType[publiccode.ValidationResults](results); ok {
		for _, res := range vr {
			if _, ok := errors.AsType[publiccode.ValidationWarning](res); ok {
				return true
			}
		}
	}

	return false
}
