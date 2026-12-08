package engine

import (
	"strings"
	"testing"

	"autoemailer/internal/store"
)

var pdfQs = []store.Question{{ID: "n", Title: "Name"}, {ID: "c", Title: "City"}}

func TestPDFNameFillsAnswersAndStaysSafe(t *testing.T) {
	a := map[string]string{"n": "Jon Cruz", "c": "../../etc"}
	if got := PDFName("Certificate - {{Name}}", pdfQs, a); got != "Certificate - Jon Cruz.pdf" {
		t.Fatalf("got %q", got)
	}
	got := PDFName("{{City}}.pdf", pdfQs, a)
	if strings.ContainsAny(got, "/\\") || strings.Contains(got, "..") || !strings.HasSuffix(got, ".pdf") {
		t.Fatalf("unsafe name %q", got)
	}
	if got := PDFName("{{Name}}", pdfQs, map[string]string{}); got != "attachment.txt.pdf" && !strings.HasSuffix(got, ".pdf") {
		t.Fatalf("empty answer should still give a pdf name, got %q", got)
	}
}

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
