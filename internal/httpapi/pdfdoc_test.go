package httpapi

import (
	"encoding/base64"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"autoemailer/internal/store"
)

func docAPI(t *testing.T) (http.Handler, int64) {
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
	return (&Server{Store: st}).Handler(), f.ID
}

func TestPDFDocValidation(t *testing.T) {
	h, id := docAPI(t)
	path := "/api/forms/" + strconv.FormatInt(id, 10) + "/pdf"
	ok := `"enabled":true,"filename":"Cert {{Name}}","title":"Hi {{Name}}","body":"x","footer":"","color":"#4338CA"`
	if c, m := call(h, "PUT", path, `{`+ok+`}`); c != 200 || m["enabled"] != true {
		t.Fatalf("good request: %d %v", c, m)
	}
	for name, b := range map[string]string{
		"unknown question": `{"enabled":true,"filename":"a","title":"{{Nope}}","body":"x","footer":"","color":"#4338CA"}`,
		"css injection":    `{"enabled":true,"filename":"a","title":"t","body":"x","footer":"","color":"red;}"}`,
		"empty file name":  `{"enabled":true,"filename":" ","title":"t","body":"x","footer":"","color":"#4338CA"}`,
		"nothing to print": `{"enabled":true,"filename":"a","title":"","body":" ","footer":"","color":"#4338CA"}`,
		"huge body":        `{"enabled":true,"filename":"a","title":"t","body":"` + strings.Repeat("x", 5001) + `","footer":"","color":"#4338CA"}`,
		"html logo":        `{"enabled":true,"filename":"a","title":"t","body":"x","footer":"","color":"#4338CA","logo":"data:image/png;base64,` + base64.StdEncoding.EncodeToString([]byte("<html>")) + `"}`,
	} {
		if c, _ := call(h, "PUT", path, b); c != 400 {
			t.Errorf("%s should be 400, got %d", name, c)
		}
	}
	png := append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 20)...)
	withLogo := `{` + ok + `,"logo":"data:image/png;base64,` + base64.StdEncoding.EncodeToString(png) + `"}`
	if c, m := call(h, "PUT", path, withLogo); c != 200 || m["hasLogo"] != true {
		t.Fatalf("png logo: %d %v", c, m)
	}
	if c, m := call(h, "GET", path+"/logo", ""); c != 200 || !strings.HasPrefix(m["data"].(string), "data:image/png;base64,") {
		t.Fatalf("logo fetch: %d %v", c, m)
	}
	if c, m := call(h, "PUT", path, `{`+ok+`,"removeLogo":true}`); c != 200 || m["hasLogo"] != false {
		t.Fatalf("remove logo: %d %v", c, m)
	}
}
