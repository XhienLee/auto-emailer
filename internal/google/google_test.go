package google

import (
	"context"
	"errors"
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
