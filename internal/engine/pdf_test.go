package engine

import (
	"strings"
	"testing"

	"autoemailer/internal/store"
)

var pdfQs = []store.Question{{ID: "n", Title: "Name"}, {ID: "c", Title: "City"}}

func TestPDFReplacementsCoverEveryQuestionAndCleanValues(t *testing.T) {
	long := strings.Repeat("x", 5000)
	m := PDFReplacements(pdfQs, map[string]string{"n": "A\x00B‮C", "c": long})
	if m["{{Name}}"] != "ABC" {
		t.Fatalf("control and bidi characters must be removed, got %q", m["{{Name}}"])
	}
	if len([]rune(m["{{City}}"])) > maxPDFValue+1 {
		t.Fatal("long answers must be cut")
	}
	if v, ok := PDFReplacements(pdfQs, nil)["{{City}}"]; !ok || v != "" {
		t.Fatal("an unanswered question must clear its placeholder, not leave {{City}} on the PDF")
	}
}
