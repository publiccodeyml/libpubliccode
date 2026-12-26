<!-- markdownlint-disable MD033 -->
<!-- MD033/no-inline-html -->
# publiccode.yml parser for Go

A Go parser and validator for [publiccode.yml](https://github.com/publiccodeyml/publiccode.yml)
files.

`publiccode.yml` is an international standard for describing public software, which
should be placed at the root of Free/Libre and Open Source software repositories.

This parser performs syntactic and semantic validation according to the
[official spec](https://yml.publiccode.tools).

## Features

- Go library and CLI tool (`publiccode-parser`)
- Supports the latest version of the `publiccode.yml` Standard
- `publiccode-parser` can output validation errors as JSON or in
  [errorformat](https://vim-jp.org/vimdoc-en/quickfix.html#error-file-format)
  friendly way
- Verifies the existence of URLs by checking the response for URL fields
  (can be disabled), including Mercurial repositories served over HTTP(S)

## As a library

```go
parser, err := publiccode.NewDefaultParser()

// error handling

publicCode, err := parser.Parse("/path/to/local/dir/publiccode.yml")
// OR
// publicCode, err := parser.Parse("https://raw.githubusercontent.com/example/example/HEAD/publiccode.yml")
```

[![Go Reference](https://pkg.go.dev/badge/github.com/publiccodeyml/libpubliccode/v5.svg)](https://pkg.go.dev/github.com/publiccodeyml/libpubliccode/v5)

## From command line

The `publiccode-parser` binary can be used to validate a `publiccode.yml`
from the command line.

To get the latest version use:

```shell
go install github.com/publiccodeyml/libpubliccode/v5/publiccode-parser@latest
```

Or get a precompiled package from the [release page](https://github.com/publiccodeyml/libpubliccode/releases/latest)

Example:

```shell
$ publiccode-parser mypubliccode.yml
mypubliccode.yml:36:1: error: developmentStatus: developmentStatus must be one of the following: "concept", "development", "beta", "stable" or "obsolete"
mypubliccode.yml:12:5: warning: description.en.genericName: This key is DEPRECATED and will be removed in v1. It's safe to drop it
mypubliccode.yml:48:3: warning: legal.authorsFile: This key is DEPRECATED and will be removed in v1. It's safe to drop it
```

The argument can also be the URL of a remote `publiccode.yml`, so you can
check the publiccode.yml of a published repository without cloning it:

```shell
publiccode-parser https://raw.githubusercontent.com/publiccodeyml/libpubliccode/main/publiccode.yml
```

Run `publiccode-parser --help` for the available command line flags.

The tool returns 0 in case of successful validation, 1 when the file has
validation errors or can't be read and 2 when it's invoked with no file
argument or an unknown flag. Warnings return 0 by default. Use
`--warnings-as-errors` to return 1 on validation warnings too, including
with `--json`.

With `--json` the same exit codes apply and the output is always a
JSON list, empty when there is nothing to report.

## Contributing

Contributing is always appreciated.
Feel free to open issues, fork or submit a Pull Request.
If you want to know more about how to add new fields, check out the
[publiccode.yml project](https://github.com/publiccodeyml/publiccode.yml)
and its [CONTRIBUTING.md](https://github.com/publiccodeyml/publiccode.yml/blob/main/CONTRIBUTING.md)
guidelines.
Read [CONTRIBUTING.md](CONTRIBUTING.md) and the
[AI tools policy](AI_POLICY.md) before you open an issue or a pull
request.

## See also

- [publiccode-parser-php](https://github.com/bfabio/publiccode-parser-php) - PHP
  bindings for this library
- [publiccode-crawler](https://github.com/publiccodeyml/publiccode-crawler) - a Go
  crawler that uses this library

## Maintainers

This software is maintained by community contributors.

## License

Licensed under the EUPL 1.2.
The version control system provides attribution for specific lines of code.
