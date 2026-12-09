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

func TestSlidesNeedsATemplateAndDrivePermissionBeforeItTurnsOn(t *testing.T) {
	h, st, id := pdfAPI(t)
	mode := "/api/forms/" + itoa(id) + "/pdf/mode"
	if c, _ := call(h, "PUT", mode, `{"mode":"slides"}`); c != 400 {
		t.Fatalf("no template yet must be refused, got %d", c)
	}
	_ = st.SetSlidesTemplate(id, "abc", "Deck", true)
	if c, m := call(h, "PUT", mode, `{"mode":"slides"}`); c != 409 || !strings.Contains(m["error"].(string), "Drive") {
		t.Fatalf("without Drive access it must be refused: %d %v", c, m)
	}
	_ = st.SetSetting("drive_file", "1")
	if c, _ := call(h, "PUT", mode, `{"mode":"slides"}`); c != 200 {
		t.Fatalf("an app-made deck needs only the narrow permission, got %d", c)
	}
	// A deck chosen by link is not app-made: the narrow permission cannot reach it.
	_ = st.SetSlidesTemplate(id, "other", "Theirs", false)
	if c, _ := call(h, "PUT", mode, `{"mode":"slides"}`); c != 409 {
		t.Fatalf("a deck the app did not make needs full Drive access, got %d", c)
	}
}

func TestSlidesByLinkNeedsFullDriveAndChecksTheFileName(t *testing.T) {
	h, st, id := pdfAPI(t)
	path := "/api/forms/" + itoa(id) + "/pdf/slides"
	if c, _ := call(h, "PUT", path, `{"filename":"{{Nope}}"}`); c != 400 {
		t.Fatalf("unknown question in the file name: %d", c)
	}
	if c, _ := call(h, "PUT", path, `{"filename":"  "}`); c != 400 {
		t.Fatalf("empty file name: %d", c)
	}
	if c, m := call(h, "PUT", path, `{"filename":"Cert {{Name}}","link":"`+goodLink+`"}`); c != 409 || !strings.Contains(m["error"].(string), "full") {
		t.Fatalf("a link without full Drive access must be refused: %d %v", c, m)
	}
	_ = st.SetSetting("drive_full", "1")
	if c, _ := call(h, "PUT", path, `{"filename":"a","link":"https://example.com/x"}`); c != 400 {
		t.Fatalf("not a Slides link: %d", c)
	}
	if c, m := call(h, "PUT", path, `{"filename":"Cert {{Name}}"}`); c != 200 || m["filename"] != "Cert {{Name}}" {
		t.Fatalf("saving only the file name needs no Google: %d %v", c, m)
	}
}

func TestSlidesActionsRefuseWithoutDriveAccess(t *testing.T) {
	h, _, id := pdfAPI(t)
	base := "/api/forms/" + itoa(id) + "/pdf/slides"
	if c, _ := call(h, "POST", base+"/create", ``); c != 409 {
		t.Fatalf("create without Drive access: %d", c)
	}
	if c, _ := call(h, "PUT", base+"/import?name=a.pptx", `x`); c != 409 {
		t.Fatalf("import without Drive access: %d", c)
	}
}

func TestUnlinkingSlidesSwitchesTheModeOffButKeepsTheFileName(t *testing.T) {
	h, st, id := pdfAPI(t)
	_ = st.SetSlidesTemplate(id, "abc", "Deck", true)
	_ = st.SetSlidesFilename(id, "Mine {{Name}}")
	_ = st.SetPDFMode(id, store.PDFSlides)
	if c, m := call(h, "DELETE", "/api/forms/"+itoa(id)+"/pdf/slides", ``); c != 200 || m["hasTemplate"] != false || m["filename"] != "Mine {{Name}}" {
		t.Fatalf("%d %v", c, m)
	}
	if mode, _ := st.PDFMode(id); mode != store.PDFOff {
		t.Fatalf("mode must be off after unlinking, got %q", mode)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
