package engine

import (
	"bytes"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"

	"autoemailer/internal/store"
)

func TestRenderHTMLEscapesAnswers(t *testing.T) {
	lookup := func(string) string { return `<script>alert(1)</script> & "quotes"` }
	got := Render("Hi {{Name}}", HTMLText, HTMLText, lookup)
	if strings.Contains(got, "<script>") {
		t.Fatalf("raw script tag survived: %q", got)
	}
	if !strings.Contains(got, "&lt;script&gt;") || !strings.Contains(got, "&amp;") {
		t.Fatalf("answer was not escaped: %q", got)
	}
}

func TestSubjectCannotInjectHeaders(t *testing.T) {
	lookup := func(string) string { return "Jon\r\nBcc: victim@example.com" }
	got := CleanHeader(Render("Hello {{Name}}", func(s string) string { return s }, CleanHeader, lookup))
	if strings.ContainsAny(got, "\r\n") {
		t.Fatalf("line break in subject: %q", got)
	}
}

func TestCleanHeaderCapsLength(t *testing.T) {
	if n := len([]rune(CleanHeader(strings.Repeat("a", 500)))); n != 200 {
		t.Fatalf("want 200 runes, got %d", n)
	}
}

func TestCleanTextDropsBidiAndControls(t *testing.T) {
	got := CleanText("a\u202eb\x00c\r\nd")
	if got != "abc\nd" {
		t.Fatalf("got %q", got)
	}
}

func TestValidateRecipient(t *testing.T) {
	good := []string{"maya@example.com", "a.b+tag@sub.example.co.uk"}
	for _, s := range good {
		if _, err := ValidateRecipient(s); err != nil {
			t.Errorf("%q should be valid: %v", s, err)
		}
	}
	bad := []string{
		"jon@gmial", "Jon <jon@example.com>", "a@b.com, c@d.com", "a@b.com\r\nBcc: x@y.com",
		"no-at-sign", "@example.com", "jon@example.", "\"quoted\"@example.com", "a@b.com;c@d.com",
	}
	for _, s := range bad {
		if _, err := ValidateRecipient(s); err == nil {
			t.Errorf("%q should be rejected", s)
		}
	}
	if _, err := ValidateRecipient("   "); err != ErrNoRecipient {
		t.Errorf("blank should be ErrNoRecipient, got %v", err)
	}
}

func TestTokens(t *testing.T) {
	got := Tokens("Hi {{ Name }}, see {{Workshop}} and {{name}} again")
	if len(got) != 2 || got[0] != "Name" || got[1] != "Workshop" {
		t.Fatalf("got %v", got)
	}
}

func TestBackoff(t *testing.T) {
	if Backoff(1) != time.Minute || Backoff(2) != 5*time.Minute || Backoff(99) != 6*time.Hour || Backoff(0) != time.Minute {
		t.Fatal("unexpected backoff values")
	}
}

func TestBuildMIMERejectsLineBreaks(t *testing.T) {
	_, err := BuildMIME(Message{From: "me@example.com", To: "a@b.com", Subject: "Hi\r\nBcc: x@y.com", Text: "x"})
	if err == nil {
		t.Fatal("expected an error for a subject with a line break")
	}
}

func TestBuildMIMEStructure(t *testing.T) {
	raw, err := BuildMIME(Message{
		From: "me@example.com", To: "jon@example.com", Subject: "Welcome, Zoë!",
		Text: "Hello Jon\nSecond line", HTML: "<p>Hello Jon</p>", Date: time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC), MessageID: "abc@example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("not a valid message: %v", err)
	}
	if msg.Header.Get("To") != "jon@example.com" || msg.Header.Get("Auto-Submitted") != "auto-replied" {
		t.Fatalf("headers wrong: %v", msg.Header)
	}
	subj, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil || subj != "Welcome, Zoë!" {
		t.Fatalf("subject: %q %v", subj, err)
	}
	mt, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/alternative" {
		t.Fatalf("content type: %q %v", mt, err)
	}
	mr := multipart.NewReader(msg.Body, params["boundary"])
	var types []string
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(p)
		ct, _, _ := mime.ParseMediaType(p.Header.Get("Content-Type"))
		types = append(types, ct)
		if ct == "text/plain" && !strings.Contains(string(b), "Second line") {
			t.Fatalf("plain part lost text: %q", b)
		}
	}
	if len(types) != 2 || types[0] != "text/plain" || types[1] != "text/html" {
		t.Fatalf("parts: %v", types)
	}
}

func testJob() *store.Job {
	return &store.Job{
		FormTitle:  "Workshop sign-up",
		RecipientQ: "q-email",
		Questions:  []store.Question{{ID: "q-name", Title: "Name"}, {ID: "q-email", Title: "Your email"}},
		Subject:    "You’re in, {{Name}}!",
		Body:       "Hi {{name}},\nSee you soon.",
		Answers:    map[string]string{"q-name": "Jon", "q-email": "jon@example.com"},
	}
}

func TestPrepareHappyPath(t *testing.T) {
	p, skip := Prepare(testJob(), "me@example.com", time.Now())
	if skip != "" {
		t.Fatalf("unexpected skip: %s", skip)
	}
	if p.To != "jon@example.com" || p.Subject != "You’re in, Jon!" || !strings.Contains(p.Msg.Text, "Hi Jon,") {
		t.Fatalf("unexpected result: %+v", p)
	}
}

func TestPrepareSkipsBadOrMissingRecipient(t *testing.T) {
	j := testJob()
	j.Answers["q-email"] = "jon@gmial"
	if _, skip := Prepare(j, "me@example.com", time.Now()); !strings.Contains(skip, "looks wrong") {
		t.Fatalf("want 'looks wrong', got %q", skip)
	}
	j.Answers["q-email"] = ""
	if _, skip := Prepare(j, "me@example.com", time.Now()); !strings.Contains(skip, "no email") {
		t.Fatalf("want 'no email', got %q", skip)
	}
}

func TestPrepareNeutralisesHostileAnswer(t *testing.T) {
	j := testJob()
	j.Answers["q-name"] = "<b>Jon</b>\r\nBcc: x@y.com"
	p, skip := Prepare(j, "me@example.com", time.Now())
	if skip != "" {
		t.Fatal(skip)
	}
	if strings.ContainsAny(p.Subject, "\r\n") {
		t.Fatalf("line break in subject: %q", p.Subject)
	}
	if strings.Contains(p.Msg.HTML, "<b>Jon") {
		t.Fatalf("HTML in answer was not escaped: %q", p.Msg.HTML)
	}
	if _, err := BuildMIME(p.Msg); err != nil {
		t.Fatalf("message should still build: %v", err)
	}
}

func TestPrepareTestSendsToOwner(t *testing.T) {
	f := &store.Form{Title: "F", RecipientQ: "q-email", Subject: "Hi {{Name}}", Body: "Body {{Name}}",
		Questions: []store.Question{{ID: "q-name", Title: "Name"}, {ID: "q-email", Title: "Email"}}}
	p, skip := PrepareTest(f, "me@example.com", time.Now())
	if skip != "" || p.To != "me@example.com" || !strings.HasPrefix(p.Subject, "[Test] ") {
		t.Fatalf("got %+v skip=%q", p, skip)
	}
}

func TestRulesPickFirstMatchAndFallBack(t *testing.T) {
	j := &store.Job{
		Subject: "main", Body: "main body",
		Rules: []store.Rule{
			{QuestionID: "p", Op: "is", Value: "premium", Subject: "vip", Body: "vip body"},
			{QuestionID: "c", Op: "contains", Value: "manila", Subject: "mnl", Body: "mnl body"},
			{QuestionID: "p", Op: "isnot", Value: "standard", Subject: "notstd", Body: "x"},
		},
		Answers: map[string]string{"p": " Premium ", "c": "Quezon"},
	}
	if s, _ := PickEmail(j); s != "vip" {
		t.Fatalf("want vip (case and spaces ignored), got %q", s)
	}
	j.Answers = map[string]string{"p": "Standard", "c": "Metro Manila"}
	if s, _ := PickEmail(j); s != "mnl" {
		t.Fatalf("want mnl, got %q", s)
	}
	j.Answers = map[string]string{"p": "Standard", "c": "Cebu"}
	if s, _ := PickEmail(j); s != "main" {
		t.Fatalf("want main fallback, got %q", s)
	}
	j.Answers = map[string]string{"p": "Basic, Premium"}
	if s, _ := PickEmail(j); s != "vip" {
		t.Fatalf("multiple choice should match one choice, got %q", s)
	}
	if MatchRule(store.Rule{QuestionID: "p", Op: "is", Value: ""}, "") {
		t.Fatal("an empty value must never match")
	}
}

func TestPrepareUsesTheCorrectedAddressButStillChecksIt(t *testing.T) {
	job := func(override string) *store.Job {
		return &store.Job{FormTitle: "W", RecipientQ: "e", Questions: []store.Question{{ID: "e", Title: "Email"}},
			Subject: "Hi", Body: "Body", Answers: map[string]string{"e": "maya@gmial"}, ToOverride: override}
	}
	if p, skip := Prepare(job("maya@gmail.com"), "me@example.com", time.Now()); skip != "" || p.To != "maya@gmail.com" || p.Msg.To != "maya@gmail.com" {
		t.Fatalf("corrected address: %+v skip=%q", p, skip)
	}
	if _, skip := Prepare(job(""), "me@example.com", time.Now()); skip == "" {
		t.Fatal("without a correction the bad address is still skipped")
	}
	for _, bad := range []string{"a@b.co\r\nBcc: x@y.co", "a@b.co, c@d.co", "<a@b.co>", "nobody"} {
		if _, skip := Prepare(job(bad), "me@example.com", time.Now()); skip == "" {
			t.Errorf("unsafe correction %q must be refused", bad)
		}
	}
}
