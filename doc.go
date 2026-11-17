// Package publiccode parses and validates publiccode.yml files describing
// public software according to the publiccode.yml standard.
//
// Use [NewDefaultParser] to create a parser and [Parser.Parse] to read a local
// file or an HTTP(S) URL. Use [NewParser] with [ParserConfig] to configure
// external resource checks and other parser settings.
// [Parser.ParseWithContext] and [Parser.ParseStreamWithContext] take a context
// that stops the network checks, for example when the caller stops waiting.
//
// Parsing can return a [ValidationResults] error containing [ValidationError]
// or [ValidationWarning] values, including when there are only warnings.
// Inspect the results before accepting the returned [PublicCode].
package publiccode
