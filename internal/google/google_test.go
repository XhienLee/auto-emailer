package google

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseFormID(t *testing.T) {
	id := "1AbCdEfGhIjKlMnOpQrStUvWxYz0123456789_-aB"
	cases := []struct {
		in   string
		want string
		err  error
	}{
		{"https://docs.google.com/forms/d/" + id + "/edit", id, nil},
		{"docs.google.com/forms/d/" + id + "/edit?usp=sharing", id, nil},
		{"https://docs.google.com/forms/u/0/d/" + id + "/edit", id, nil},
		{id, id, nil},
		{"https://docs.google.com/forms/d/e/1FAIpQLSabc123/viewform", "", ErrPublicLink},
		{"https://example.com/forms/d/abc", "", ErrBadLink},
		{"", "", ErrBadLink},
	}
	for _, c := range cases {
		got, err := ParseFormID(c.in)
		if got != c.want || !errors.Is(err, c.err) {
			t.Errorf("ParseFormID(%q) = %q, %v; want %q, %v", c.in, got, err, c.want, c.err)
		}
	}
}

func TestClassify(t *testing.T) {
	cases := []struct {
		status int
		body   string
		want   Kind
	}{
		{401, "", Reauth}, {429, "", Temporary}, {503, "", Temporary},
		{403, `{"error":{"errors":[{"reason":"rateLimitExceeded"}]}}`, Temporary},
		{403, `{"error":{"errors":[{"reason":"insufficientPermissions"}]}}`, Permanent},
		{400, "invalid To header", Permanent}, {404, "", Permanent},
	}
	for _, c := range cases {
		if got := classify(c.status, c.body); got != c.want {
			t.Errorf("classify(%d,%q) = %v, want %v", c.status, c.body, got, c.want)
		}
	}
}

func TestListResponsesPagesAndSorts(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if !strings.HasSuffix(r.URL.Path, "/responses") {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		if got := r.URL.Query().Get("filter"); got != "timestamp >= 2026-12-01T00:00:00Z" {
			t.Errorf("filter = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("pageToken") == "" {
			w.Write([]byte(`{"responses":[{"responseId":"r2","lastSubmittedTime":"2026-12-03T10:00:00Z","answers":{"q1":{"textAnswers":{"answers":[{"value":"Zed"}]}}}}],"nextPageToken":"p2"}`))
			return
		}
		w.Write([]byte(`{"responses":[{"responseId":"r1","lastSubmittedTime":"2026-12-02T10:00:00Z","respondentEmail":"a@b.com","answers":{"q1":{"textAnswers":{"answers":[{"value":"Ann"},{"value":"Lee"}]}}}}]}`))
	}))
	defer srv.Close()
	old := formsBase
	formsBase = srv.URL
	defer func() { formsBase = old }()

	rs, err := ListResponses(context.Background(), srv.Client(), "FORM", "2026-12-01T00:00:00Z")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(rs) != 2 {
		t.Fatalf("calls=%d responses=%d", calls, len(rs))
	}
	if rs[0].ID != "r1" || rs[1].ID != "r2" {
		t.Fatalf("not sorted oldest first: %v %v", rs[0].ID, rs[1].ID)
	}
	if rs[0].Answers["q1"] != "Ann, Lee" || rs[0].Respondent != "a@b.com" {
		t.Fatalf("answers not parsed: %+v", rs[0])
	}
}

func TestGetFormReadsQuestions(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"formId":"F","info":{"title":"Workshop"},"items":[
			{"title":"Name","questionItem":{"question":{"questionId":"a1"}}},
			{"title":"Section break"},
			{"title":" Your email ","questionItem":{"question":{"questionId":"b2"}}}]}`))
	}))
	defer srv.Close()
	old := formsBase
	formsBase = srv.URL
	defer func() { formsBase = old }()
	f, err := GetForm(context.Background(), srv.Client(), "F")
	if err != nil {
		t.Fatal(err)
	}
	if f.Title != "Workshop" || len(f.Questions) != 2 || f.Questions[1].Title != "Your email" {
		t.Fatalf("unexpected form: %+v", f)
	}
}

func TestSendRawErrorsAreClassified(t *testing.T) {
	for _, c := range []struct {
		status int
		want   Kind
	}{{429, Temporary}, {400, Permanent}, {401, Reauth}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.status)
			w.Write([]byte(`{"error":"x"}`))
		}))
		old := gmailSendURL
		gmailSendURL = srv.URL
		_, err := SendRaw(context.Background(), srv.Client(), []byte("raw"))
		gmailSendURL = old
		srv.Close()
		if err == nil || KindOf(err) != c.want {
			t.Errorf("status %d: err=%v kind=%v want %v", c.status, err, KindOf(err), c.want)
		}
	}
}

func TestSendRawReturnsID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"id":"msg123"}`))
	}))
	defer srv.Close()
	old := gmailSendURL
	gmailSendURL = srv.URL
	defer func() { gmailSendURL = old }()
	id, err := SendRaw(context.Background(), srv.Client(), []byte("raw"))
	if err != nil || id != "msg123" {
		t.Fatalf("id=%q err=%v", id, err)
	}
}

func TestParseSlidesID(t *testing.T) {
	id := "1AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
	for _, in := range []string{
		"https://docs.google.com/presentation/d/" + id + "/edit#slide=id.p",
		"  https://docs.google.com/presentation/d/" + id + "/edit?usp=sharing ", id,
	} {
		if got, err := ParseSlidesID(in); err != nil || got != id {
			t.Errorf("%q -> %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "hello", "https://docs.google.com/document/d/" + id + "/edit", "short"} {
		if _, err := ParseSlidesID(bad); err == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

func fakeDrive(t *testing.T, failExport bool) (deleted *bool, replaced *[]string) {
	t.Helper()
	d, rep := false, []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/copy"):
			w.Write([]byte(`{"id":"copy123"}`))
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, ":batchUpdate"):
			var in struct {
				Requests []struct {
					R struct {
						C struct{ Text string } `json:"containsText"`
						T string                `json:"replaceText"`
					} `json:"replaceAllText"`
				}
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			for _, q := range in.Requests {
				rep = append(rep, q.R.C.Text+"="+q.R.T)
			}
			w.Write([]byte(`{}`))
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/export"):
			if failExport {
				http.Error(w, "boom", 500)
				return
			}
			w.Write([]byte("%PDF-1.4 fake"))
		case r.Method == "DELETE":
			d = true
			w.WriteHeader(204)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, 404)
		}
	}))
	t.Cleanup(srv.Close)
	od, os := driveBase, slidesBase
	driveBase, slidesBase = srv.URL+"/drive", srv.URL+"/slides"
	t.Cleanup(func() { driveBase, slidesBase = od, os })
	return &d, &rep
}

func TestMakePDFCopiesFillsExportsAndDeletes(t *testing.T) {
	deleted, replaced := fakeDrive(t, false)
	pdf, err := MakePDF(context.Background(), http.DefaultClient, "tpl", map[string]string{"{{Name}}": "Jon", "{{Name 2}}": "X"})
	if err != nil || !strings.HasPrefix(string(pdf), "%PDF") {
		t.Fatalf("pdf=%q err=%v", pdf, err)
	}
	if !*deleted {
		t.Fatal("the temporary copy must be deleted")
	}
	if len(*replaced) != 2 || (*replaced)[0] != "{{Name 2}}=X" {
		t.Fatalf("longest placeholder must go first: %v", *replaced)
	}
}

func TestMakePDFStillDeletesTheCopyWhenExportFails(t *testing.T) {
	deleted, _ := fakeDrive(t, true)
	if _, err := MakePDF(context.Background(), http.DefaultClient, "tpl", nil); err == nil || KindOf(err) != Temporary {
		t.Fatalf("want a temporary error, got %v", err)
	}
	if !*deleted {
		t.Fatal("the copy must be deleted even when export fails")
	}
}

func TestCreateTemplateMakesDeckAndFillsStarterText(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/slides/presentations":
			w.Write([]byte(`{"presentationId":"P1","slides":[{"pageElements":[{"objectId":"t","shape":{"placeholder":{"type":"CENTERED_TITLE"}}},{"objectId":"s","shape":{"placeholder":{"type":"SUBTITLE"}}}]}]}`))
		case r.Method == "POST" && r.URL.Path == "/slides/presentations/P1:batchUpdate":
			b, _ := io.ReadAll(r.Body)
			got = string(b)
			w.Write([]byte(`{}`))
		default:
			http.Error(w, "unexpected "+r.URL.Path, 404)
		}
	}))
	defer srv.Close()
	old := slidesBase
	slidesBase = srv.URL + "/slides"
	defer func() { slidesBase = old }()
	id, err := CreateTemplate(context.Background(), http.DefaultClient, "Deck", "Hello {{Name}}", "More")
	if err != nil || id != "P1" {
		t.Fatalf("id=%q err=%v", id, err)
	}
	if !strings.Contains(got, "Hello {{Name}}") || !strings.Contains(got, `"objectId":"s"`) {
		t.Fatalf("starter text not inserted: %s", got)
	}
}

func TestImportPPTXUploadsWithConversionToSlides(t *testing.T) {
	var ctype, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/upload/files" {
			http.Error(w, "unexpected", 404)
			return
		}
		ctype = r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		w.Write([]byte(`{"id":"D9"}`))
	}))
	defer srv.Close()
	old := uploadBase
	uploadBase = srv.URL + "/upload"
	defer func() { uploadBase = old }()
	id, err := ImportPPTX(context.Background(), http.DefaultClient, "Cert", []byte("PKdata"))
	if err != nil || id != "D9" {
		t.Fatalf("id=%q err=%v", id, err)
	}
	if !strings.HasPrefix(ctype, "multipart/related") || !strings.Contains(body, "application/vnd.google-apps.presentation") || !strings.Contains(body, "PKdata") {
		t.Fatalf("bad upload: %s\n%s", ctype, body)
	}
}

func TestSetClientSwapsCredentialsAndCancelsAStartedSignIn(t *testing.T) {
	a := NewAuth("", "", "http://127.0.0.1:1/cb")
	if a.Configured() {
		t.Fatal("empty credentials must not count as configured")
	}
	a.SetClient("id.apps.googleusercontent.com", "secret-secret")
	if !a.Configured() || a.ClientID() != "id.apps.googleusercontent.com" {
		t.Fatal("new credentials not used")
	}
	u := a.Start()
	if !strings.Contains(u, "client_id=id.apps.googleusercontent.com") {
		t.Fatalf("sign-in URL must use the new client id: %s", u)
	}
	a.SetClient("other.apps.googleusercontent.com", "x-secret-x")
	if _, err := a.Finish(context.Background(), "whatever", "code"); err == nil {
		t.Fatal("a sign-in started with the old credentials must not complete")
	}
}
