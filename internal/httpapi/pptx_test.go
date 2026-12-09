package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"autoemailer/internal/store"
)

func pptxServer(t *testing.T) (http.Handler, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	err = st.AddForm(&store.Form{GoogleID: "g", Title: "W", RecipientQ: "e", Checkpoint: "2026-12-01T00:00:00Z",
		Questions: []store.Question{{ID: "n", Title: "Name"}, {ID: "e", Title: "Email"}}, Subject: "s", Body: "b"})
	if err != nil {
		t.Fatal(err)
	}
	return (&Server{Store: st}).Handler(), st
}

func upload(h http.Handler, path string, data []byte) (int, map[string]any) {
	r := httptest.NewRequest("PUT", path, bytes.NewReader(data))
	r.Header.Set("Content-Type", "application/vnd.openxmlformats-officedocument.presentationml.presentation")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

func TestPPTXUploadSaveAndRemove(t *testing.T) {
	h, st := pptxServer(t)
	data, err := os.ReadFile("../engine/testdata/template.pptx")
	if err != nil {
		t.Fatal(err)
	}
	if c, m := call(h, "PUT", "/api/forms/1/pdf/mode", `{"mode":"pptx"}`); c != 400 || !strings.Contains(m["error"].(string), "Upload") {
		t.Fatalf("cannot turn on without a file: %d %v", c, m)
	}
	c, m := upload(h, "/api/forms/1/pdf/pptx/file?name=../my%20slides.pptx", data)
	if c != 200 || m["hasTemplate"] != true || m["templateName"] != "my slides.pptx" {
		t.Fatalf("upload: %d %v", c, m)
	}
	if ph, _ := m["placeholders"].([]any); len(ph) != 2 || ph[0] != "Name" || ph[1] != "Email" {
		t.Fatalf("placeholders: %v", m["placeholders"])
	}
	if c, m := call(h, "PUT", "/api/forms/1/pdf/pptx", `{"filename":"Cert {{Nope}}"}`); c != 400 || !strings.Contains(m["error"].(string), "Nope") {
		t.Fatalf("unknown question in the file name: %d %v", c, m)
	}
	if c, m := call(h, "PUT", "/api/forms/1/pdf/pptx", `{"filename":"  "}`); c != 400 {
		t.Fatalf("empty name: %d %v", c, m)
	}
	if c, m := call(h, "PUT", "/api/forms/1/pdf/pptx", `{"filename":"Cert {{Name}}"}`); c != 200 || m["filename"] != "Cert {{Name}}" {
		t.Fatalf("save: %d %v", c, m)
	}
	if c, m := call(h, "PUT", "/api/forms/1/pdf/mode", `{"mode":"pptx"}`); c != 200 || m["mode"] != "pptx" {
		t.Fatalf("turn on: %d %v", c, m)
	}
	job, _ := st.PPTXFile(1)
	if !bytes.Equal(job.Template, data) {
		t.Fatal("the stored file must be exactly what was uploaded")
	}
	if c, m := call(h, "DELETE", "/api/forms/1/pdf/pptx/file", ""); c != 200 || m["hasTemplate"] != false {
		t.Fatalf("remove: %d %v", c, m)
	}
	if m, _ := st.PDFMode(1); m != "off" {
		t.Fatalf("removing the file must switch the PDF off, mode is %q", m)
	}
}

func TestPPTXUploadRejectsBadFiles(t *testing.T) {
	h, st := pptxServer(t)
	for name, body := range map[string][]byte{"text": []byte("not a zip"), "empty": {}, "huge": make([]byte, 16<<20)} {
		if c, _ := upload(h, "/api/forms/1/pdf/pptx/file?name=x.pptx", body); c != 400 && c != 413 {
			t.Errorf("%s: got %d", name, c)
		}
	}
	if d, _ := st.PPTX(1); d.HasTemplate {
		t.Fatal("a rejected file must not be stored")
	}
	if c, _ := upload(h, "/api/forms/99/pdf/pptx/file?name=x.pptx", []byte("x")); c != 404 {
		t.Fatalf("unknown form: %d", c)
	}
}
