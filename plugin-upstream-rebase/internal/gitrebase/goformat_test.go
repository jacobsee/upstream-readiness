package gitrebase

import (
	"strings"
	"testing"
)

func TestGoFormat(t *testing.T) {
	// Spaces where gofmt wants tabs: the classic hand-merge damage.
	res := GoFormat("package p\n\nfunc f() {\n    return\n}\n")
	if len(res.Errors) != 0 || res.Formatted == nil || !res.Changed {
		t.Fatalf("space-indented file: %+v", res)
	}
	if want := "package p\n\nfunc f() {\n\treturn\n}\n"; *res.Formatted != want {
		t.Errorf("formatted = %q, want %q", *res.Formatted, want)
	}

	clean := GoFormat(*res.Formatted)
	if clean.Changed || len(clean.Errors) != 0 {
		t.Errorf("gofmt-clean file reported changed: %+v", clean)
	}

	// A brace lost while deleting marker lines: reported at its line.
	broken := GoFormat("package p\n\nfunc f() {\n\tif true {\n\t\treturn\n}\n")
	if broken.Formatted != nil || len(broken.Errors) == 0 {
		t.Fatalf("unbalanced file: %+v", broken)
	}
	if e := broken.Errors[0]; e.Line < 1 || e.Column < 1 || !strings.Contains(e.Message, "expected") {
		t.Errorf("error = %+v", e)
	}
}
