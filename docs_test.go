package notifier_test

// Documentation presence tests (spec §6 "Doc"): each asserts that a required
// statement is in the library's package documentation or the README. What
// the statement says is checked in review; these keep it from disappearing.

import (
	"go/parser"
	"go/token"
	"os"
	"slices"
	"strings"
	"testing"
)

// paragraphs splits text at blank lines into paragraphs, each with its
// whitespace collapsed and its letters lower-cased.
func paragraphs(text string) []string {
	var out []string
	for _, p := range strings.Split(text, "\n\n") {
		if p = strings.ToLower(strings.Join(strings.Fields(p), " ")); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// packageDoc returns the package documentation in doc.go.
func packageDoc(t *testing.T) string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "doc.go", nil, parser.ParseComments|parser.PackageClauseOnly)
	if err != nil {
		t.Fatal(err)
	}
	if f.Doc == nil {
		t.Fatal("doc.go has no package documentation")
	}
	return f.Doc.Text()
}

// readme returns README.md.
func readme(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// assertSomeParagraphHas fails unless some paragraph of doc, from source,
// contains every one of terms (case and line breaks ignored).
func assertSomeParagraphHas(t *testing.T, source, doc string, terms ...string) {
	t.Helper()
	for _, p := range paragraphs(doc) {
		all := true
		for _, term := range terms {
			if !strings.Contains(p, strings.ToLower(term)) {
				all = false
				break
			}
		}
		if all {
			return
		}
	}
	t.Errorf("%s has no paragraph stating all of %q", source, terms)
}

// LIB-O1 (D8): the library's and the executable's documentation say that
// dispatch, arrival, completion and handler-call order are unspecified: no
// ordering is guaranteed.
func TestDocs_NoOrderingContract(t *testing.T) {
	ordering := []string{"no ordering is guaranteed", "dispatch", "arrival", "completion"}
	assertSomeParagraphHas(t, "the package documentation", packageDoc(t), slices.Concat(ordering, []string{"handler calls"})...)
	assertSomeParagraphHas(t, "README.md", readme(t), slices.Concat(ordering, []string{"input order", "failure reports"})...)
}

// EXE-G4 (D24): the README says that SIGKILL, and any other termination
// that cannot be caught, bypasses graceful shutdown, outcome reports and the
// summary.
func TestDocs_SIGKILLLimitation(t *testing.T) {
	assertSomeParagraphHas(t, "README.md", readme(t),
		"SIGKILL", "any other termination that cannot be caught", "graceful shutdown", "outcome reports", "summary")
}
