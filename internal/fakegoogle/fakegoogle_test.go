package fakegoogle_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"autoemailer/internal/fakegoogle"
	"autoemailer/internal/google"
)

// The fake must behave like Google as far as the app's own Google client can tell.
func TestAppClientAgainstFake(t *testing.T) {
	f := fakegoogle.New()
	srv := httptest.NewServer(f.Handler())
	defer srv.Close()
	if err := google.UseFake(srv.URL); err != nil {
		t.Fatal(err)
	}
	f.AddForm("form-id-0000000000000001", "Survey", "Name", "Email")
	ctx := context.Background()

	// Without the token it is refused, like Google.
	if _, err := google.GetForm(ctx, http.DefaultClient, "form-id-0000000000000001"); err == nil {
		t.Fatal("a call without the access token must be refused")
	}

	// Sign in through the fake.
	auth := google.NewAuth("id", "secret", "http://127.0.0.1:1/oauth/callback")
	authURL := auth.Start()
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := noFollow.Get(authURL)
	if err != nil || resp.StatusCode != 302 {
		t.Fatalf("auth did not redirect: %v %v", err, resp)
	}
	loc, _ := resp.Location()
	tok, err := auth.Finish(ctx, loc.Query().Get("state"), loc.Query().Get("code"))
	if err != nil {
		t.Fatalf("sign-in: %v", err)
	}
	hc := auth.ClientFor(ctx, tok)
	if email, err := google.UserEmail(ctx, hc); err != nil || email != fakegoogle.Email {
		t.Fatalf("userinfo = %q, %v", email, err)
	}

	form, err := google.GetForm(ctx, hc, "form-id-0000000000000001")
	if err != nil || form.Title != "Survey" || len(form.Questions) != 2 {
		t.Fatalf("GetForm = %+v, %v", form, err)
	}

	// Responses come back oldest first, and the "since" filter works.
	f.Submit("form-id-0000000000000001", map[string]string{"Name": "Ana", "Email": "ana@example.com"})
	time.Sleep(5 * time.Millisecond)
	cut := time.Now().UTC().Format(time.RFC3339Nano)
	time.Sleep(5 * time.Millisecond)
	f.Submit("form-id-0000000000000001", map[string]string{"Name": "Ben", "Email": "ben@example.com"})
	all, err := google.ListResponses(ctx, hc, "form-id-0000000000000001", "")
	if err != nil || len(all) != 2 || all[0].Answers["q1"] != "Ana" {
		t.Fatalf("all responses = %+v, %v", all, err)
	}
	late, _ := google.ListResponses(ctx, hc, "form-id-0000000000000001", cut)
	if len(late) != 1 || late[0].Answers["q1"] != "Ben" {
		t.Fatalf("filtered responses = %+v", late)
	}

	// Sending records a readable message.
	raw := "From: tester@example.com\r\nTo: Ana <ana@example.com>\r\nSubject: =?UTF-8?Q?Caf=C3=A9?=\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\nHello =E2=80=94 hi"
	if id, err := google.SendRaw(ctx, hc, []byte(raw)); err != nil || id == "" {
		t.Fatalf("SendRaw = %q, %v", id, err)
	}
	sent := f.Sent()
	if len(sent) != 1 || sent[0].To != "ana@example.com" || sent[0].Subject != "Café" || !strings.Contains(sent[0].Text, "Hello — hi") {
		t.Fatalf("recorded message = %+v", sent)
	}
}

func TestUseFakeRefusesRealHosts(t *testing.T) {
	for _, bad := range []string{"https://forms.googleapis.com", "http://example.com", "http://192.168.1.5:8080", "nonsense", ""} {
		if err := google.UseFake(bad); err == nil {
			t.Errorf("UseFake(%q) must be refused: it could send real tokens off this computer", bad)
		}
	}
}
