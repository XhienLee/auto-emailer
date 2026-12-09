package engine

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"autoemailer/internal/store"
)

var bq = []store.Question{{ID: "n", Title: "Name"}, {ID: "c", Title: "City"}}

func TestRenderPDFHTMLEscapesAnswersAndBlocksNetwork(t *testing.T) {
	d := store.PDFDoc{Title: "Hi {{Name}}", Body: "From {{City}}\nline two", Footer: "bye {{Name}}", Color: "red;} body{display:none"}
	h := RenderPDFHTML(d, bq, map[string]string{"n": `<script>alert(1)</script>`, "c": `"><img src=x onerror=alert(1)>`})
	for _, bad := range []string{"<script>", "<img src=x", "display:none"} {
		if strings.Contains(h, bad) {
			t.Fatalf("unsafe content %q in page:\n%s", bad, h)
		}
	}
	if !strings.Contains(h, "default-src 'none'") || !strings.Contains(h, "&lt;script&gt;") || !strings.Contains(h, "line two") {
		t.Fatalf("policy or escaping missing:\n%s", h)
	}
	if !strings.Contains(h, store.PDFColors[0]) {
		t.Fatal("an unknown colour must fall back to a safe one")
	}
}

func TestRenderPDFHTMLLogoOnlyForImages(t *testing.T) {
	d := store.PDFDoc{Logo: []byte{1, 2, 3}, LogoMime: "image/png"}
	if !strings.Contains(RenderPDFHTML(d, bq, nil), `src="data:image/png;base64,`) {
		t.Fatal("png logo should be embedded")
	}
	d.LogoMime = "text/html"
	if strings.Contains(RenderPDFHTML(d, bq, nil), "<img") {
		t.Fatal("only png and jpeg may be embedded")
	}
}

func TestPDFNameFillsAnswersAndStaysSafe(t *testing.T) {
	a := map[string]string{"n": "Jon Cruz", "c": "../../etc"}
	if got := PDFName("Certificate - {{Name}}", bq, a); got != "Certificate - Jon Cruz.pdf" {
		t.Fatalf("got %q", got)
	}
	if got := PDFName("{{City}}", bq, a); strings.ContainsAny(got, "/\\") || strings.Contains(got, "..") || !strings.HasSuffix(got, ".pdf") {
		t.Fatalf("unsafe name %q", got)
	}
}

func TestRealBrowserMakesAPDF(t *testing.T) {
	br, err := FindBrowser()
	if err != nil {
		t.Skip("no Chrome, Edge or Chromium on this computer")
	}
	if os.Getenv("CI_SKIP_BROWSER") != "" {
		t.Skip()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	att, err := MakeBrowserPDF(ctx, store.PDFDoc{Filename: "Cert {{Name}}", Title: "Certificate for {{Name}}", Body: "Hello {{Name}} from {{City}}", Color: store.PDFColors[1]},
		bq, map[string]string{"n": "Jon", "c": "Manila"})
	if err != nil {
		t.Fatalf("%v (browser %s)", err, br)
	}
	if att.Name != "Cert Jon.pdf" || att.Type != "application/pdf" || !strings.HasPrefix(string(att.Data), "%PDF") || len(att.Data) < 1000 {
		t.Fatalf("bad attachment: %s %s %d bytes", att.Name, att.Type, len(att.Data))
	}
	t.Logf("browser %s made a %d byte PDF", br, len(att.Data))
}

func TestBrowserMissingIsAClearError(t *testing.T) {
	t.Setenv("AUTOEMAILER_BROWSER", "/nonexistent/browser")
	t.Setenv("PATH", "")
	t.Setenv("ProgramFiles", "")
	if runtimeHasFixedBrowser() {
		t.Skip("a browser exists in a fixed location on this OS")
	}
	if _, err := FindBrowser(); err != ErrNoBrowser {
		t.Fatalf("want ErrNoBrowser, got %v", err)
	}
}

func runtimeHasFixedBrowser() bool {
	for _, p := range browserCandidates() {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}
