package gitrebase

import (
	"errors"
	"go/format"
	"go/scanner"
)

// SourceError is one problem that stops a Go file from parsing, at a
// 1-based line and column.
type SourceError struct {
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Message string `json:"message"`
}

// GoFormatResult is gofmt's verdict on a Go source file. Formatted is
// set (and Errors empty) when the file parses; Changed says whether
// formatting it alters anything.
type GoFormatResult struct {
	Formatted *string       `json:"formatted,omitempty"`
	Changed   bool          `json:"changed"`
	Errors    []SourceError `json:"errors,omitempty"`
}

// GoFormat runs gofmt (go/format, in process) over src. It exists for
// the conflict editor: a resolution of a Go file has to parse and is
// expected to be gofmt-clean, and a hand-edited merge is where tabs turn
// into spaces and braces go missing.
func GoFormat(src string) GoFormatResult {
	out, err := format.Source([]byte(src))
	if err == nil {
		s := string(out)
		return GoFormatResult{Formatted: &s, Changed: s != src}
	}
	var list scanner.ErrorList
	if errors.As(err, &list) {
		res := GoFormatResult{}
		for _, e := range list {
			res.Errors = append(res.Errors, SourceError{Line: e.Pos.Line, Column: e.Pos.Column, Message: e.Msg})
			if len(res.Errors) == 20 {
				break
			}
		}
		return res
	}
	return GoFormatResult{Errors: []SourceError{{Line: 1, Column: 1, Message: err.Error()}}}
}
