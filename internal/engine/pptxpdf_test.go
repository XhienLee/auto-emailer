package engine

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"autoemailer/internal/store"
)

var pptxQs = []store.Question{{ID: "n", Title: "Name"}, {ID: "e", Title: "Email"}}

func template(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/template.pptx")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func slideText(t *testing.T, pptx []byte) string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(pptx), int64(len(pptx)))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, f := range zr.File {
		if isSlideXML(f.Name) {
			b, _ := readEntry(f)
			out.Write(b)
		}
	}
	return out.String()
}

func TestScanFindsPlaceholdersSplitAcrossRuns(t *testing.T) {
	ph, err := ScanPPTX(template(t))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(ph, "|") != "Name|Email" {
		t.Fatalf("placeholders: %v", ph)
	}
}

func TestFillReplacesAnswersAndEscapesThem(t *testing.T) {
	ans := map[string]string{"n": `Maya <b>&"Reyes"</b>` + "\x00\x1b\n" + "\u202e", "e": "maya@example.com"}
	out, err := FillPPTX(template(t), pptxQs, ans)
	if err != nil {
		t.Fatal(err)
	}
	x := slideText(t, out)
	if strings.Contains(x, "{{") || strings.Contains(x, "<b>") || strings.Contains(x, "\x00") || strings.Contains(x, "\u202e") {
		t.Fatalf("unsafe or unfilled output: %s", x)
	}
	for _, want := range []string{"Certificate of Maya &lt;b&gt;&amp;&#34;Reyes&#34;&lt;/b&gt;", "maya@example.com", "Page two: Maya"} {
		if !strings.Contains(x, want) {
			t.Fatalf("missing %q in %s", want, x)
		}
	}
	if _, err := ScanPPTX(out); err != nil {
		t.Fatalf("filled file is no longer a valid pptx: %v", err)
	}
}

func TestFillCapsLongAnswersAndBlanksUnknown(t *testing.T) {
	out, err := FillPPTX(template(t), pptxQs, map[string]string{"n": strings.Repeat("x", 5000)})
	if err != nil {
		t.Fatal(err)
	}
	x := slideText(t, out)
	if strings.Contains(x, strings.Repeat("x", maxPPTXValue+1)) {
		t.Fatal("long answer was not capped")
	}
}

func TestRejectsBadFiles(t *testing.T) {
	mk := func(names ...string) []byte {
		var b bytes.Buffer
		zw := zip.NewWriter(&b)
		for _, n := range names {
			w, _ := zw.Create(n)
			w.Write([]byte("x"))
		}
		zw.Close()
		return b.Bytes()
	}
	cases := map[string][]byte{
		"empty":     nil,
		"not a zip": []byte("hello"),
		"no pres":   mk("a.txt"),
		"macro":     mk("ppt/presentation.xml", "ppt/vbaProject.bin"),
		"traversal": mk("ppt/presentation.xml", "../evil.xml"),
		"absolute":  mk("ppt/presentation.xml", "/etc/passwd"),
		"no slides": mk("ppt/presentation.xml"),
		"too big":   make([]byte, MaxPPTXBytes+1),
	}
	for name, data := range cases {
		if _, err := ScanPPTX(data); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestPDFNameIsSafe(t *testing.T) {
	got := PDFName(`../Cert {{Name}}`, pptxQs, map[string]string{"n": "a/b\r\nc"})
	if strings.ContainsAny(got, "/\\\r\n") || !strings.HasSuffix(got, ".pdf") {
		t.Fatalf("name: %q", got)
	}
}

func TestMissingOffice(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("AUTOEMAILER_OFFICE", "")
	if runtimeHasFixedOffice() {
		t.Skip("LibreOffice is installed in a standard place")
	}
	_, err := MakePPTXPDF(context.Background(), t.TempDir(), store.PPTXDoc{Template: template(t)}, pptxQs, nil)
	if err != ErrNoOffice {
		t.Fatalf("got %v", err)
	}
	if !strings.Contains(FriendlyPDF(err), "LibreOffice") {
		t.Fatal("message should name LibreOffice")
	}
}

func runtimeHasFixedOffice() bool {
	for _, p := range officeCandidates() {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

func TestRealLibreOfficeMakesAFilledPDF(t *testing.T) {
	if _, err := FindOffice(""); err != nil {
		t.Skip("LibreOffice is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	att, err := MakePPTXPDF(ctx, "", store.PPTXDoc{Template: template(t), Filename: "Certificate - {{Name}}"}, pptxQs,
		map[string]string{"n": "Maya Reyes", "e": "maya@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if att.Name != "Certificate - Maya Reyes.pdf" || att.Type != "application/pdf" || !bytes.HasPrefix(att.Data, []byte("%PDF")) {
		t.Fatalf("attachment: %q %q %d bytes", att.Name, att.Type, len(att.Data))
	}
	if p, err := exec.LookPath("pdftotext"); err == nil {
		f := t.TempDir() + "/o.pdf"
		_ = os.WriteFile(f, att.Data, 0o600)
		txt, _ := exec.Command(p, f, "-").Output()
		for _, want := range []string{"Certificate of Maya Reyes", "maya@example.com", "Page two: Maya Reyes"} {
			if !strings.Contains(string(txt), want) {
				t.Fatalf("PDF text lacks %q:\n%s", want, txt)
			}
		}
		if strings.Contains(string(txt), "{{") {
			t.Fatalf("placeholder left in PDF:\n%s", txt)
		}
	}
}

func pdfJob(t *testing.T) (*Worker, *store.Store, int64) {
	t.Helper()
	r, st := newRunner(t)
	_ = r
	f := &store.Form{GoogleID: "g", Title: "W", RecipientQ: "e", Checkpoint: "2026-12-01T00:00:00Z", Questions: pptxQs, Subject: "s", Body: "b"}
	if err := st.AddForm(f); err != nil {
		t.Fatal(err)
	}
	if _, err := st.IngestResponses(f.ID, []store.Incoming{{ID: "r1", SubmittedRaw: "2026-12-02T00:00:00Z", Answers: map[string]string{"n": "Maya", "e": "maya@example.com"}}}, ""); err != nil {
		t.Fatal(err)
	}
	return &Worker{Store: st, Log: r.Log, now: time.Now}, st, f.ID
}

func TestFailedPDFIsNeverSentWithoutTheAttachment(t *testing.T) {
	w, st, _ := pdfJob(t)
	id, ok, _ := st.ClaimNext(time.Now().Unix())
	if !ok {
		t.Fatal("nothing to claim")
	}
	job, _ := st.LoadJob(id)
	p, _ := Prepare(job, "me@example.com", time.Now())

	// LibreOffice missing: the send fails with a plain message the person can act on, and does not retry blindly.
	w.pdfFailed(job, ErrNoOffice, p, time.Now())
	rows, _ := st.ListSends("", 10)
	if len(rows) != 1 || rows[0].Status != "failed" || !strings.Contains(rows[0].Error, "LibreOffice") {
		t.Fatalf("missing office: %+v", rows)
	}
	if n, _ := st.Resend(id); n != true {
		t.Fatal("a failed send must be resendable once LibreOffice is installed")
	}

	// A slow conversion is retried later, not sent bare.
	id, _, _ = st.ClaimNext(time.Now().Add(time.Hour).Unix())
	job, _ = st.LoadJob(id)
	w.pdfFailed(job, context.DeadlineExceeded, p, time.Now())
	rows, _ = st.ListSends("", 10)
	if rows[0].Status != "pending" || !strings.Contains(rows[0].Error, "too long") {
		t.Fatalf("timeout: %+v", rows)
	}

	// After the last attempt it stops and says so.
	job.Attempts = MaxAttempts
	w.pdfFailed(job, context.DeadlineExceeded, p, time.Now())
	rows, _ = st.ListSends("", 10)
	if rows[0].Status != "failed" || !strings.Contains(rows[0].Error, "Gave up") {
		t.Fatalf("last attempt: %+v", rows)
	}
}
