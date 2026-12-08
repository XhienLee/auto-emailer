package httpapi

import (
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"autoemailer/internal/store"
)

func pdfAPI(t *testing.T) (http.Handler, *store.Store, int64) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &store.Form{GoogleID: "g", Title: "T", Subject: "s", Body: "b", Questions: []store.Question{{ID: "q1", Title: "Name"}}}
	if err := st.AddForm(f); err != nil {
		t.Fatal(err)
	}
	return (&Server{Store: st}).Handler(), st, f.ID
}

const goodLink = "https://docs.google.com/presentation/d/1AbCdEfGhIjKlMnOpQrStUvWxYz0123456789/edit"

func TestPDFSettingChecksBeforeTalkingToGoogle(t *testing.T) {
	h, st, id := pdfAPI(t)
	path := "/api/forms/" + itoa(id) + "/pdf"
	body := `{"link":"` + goodLink + `","filename":"Cert {{Name}}","enabled":true}`
	if c, m := call(h, "PUT", path, body); c != 409 || !strings.Contains(m["error"].(string), "Drive access") {
		t.Fatalf("without Drive access it must be refused: %d %v", c, m)
	}
	_ = st.SetSetting("drive_granted", "1")
	for name, b := range map[string]string{
		"not slides":  `{"link":"https://example.com/x","filename":"a","enabled":true}`,
		"no filename": `{"link":"` + goodLink + `","filename":"  ","enabled":true}`,
		"bad token":   `{"link":"` + goodLink + `","filename":"{{Nope}}","enabled":true}`,
	} {
		if c, _ := call(h, "PUT", path, b); c != 400 {
			t.Errorf("%s should be 400, got %d", name, c)
		}
	}
}

func TestTurningPDFOffNeedsNoGoogle(t *testing.T) {
	h, st, id := pdfAPI(t)
	_ = st.SetPDF(id, store.FormPDF{SlidesID: "abc", Filename: "x", Enabled: true})
	if c, m := call(h, "PUT", "/api/forms/"+itoa(id)+"/pdf", `{"link":"","filename":"","enabled":false}`); c != 200 || m["enabled"] != false || m["slidesId"] != "abc" {
		t.Fatalf("off should keep the template but disable it: %d %v", c, m)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
