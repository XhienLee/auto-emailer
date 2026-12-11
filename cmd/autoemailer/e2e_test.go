package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"autoemailer/internal/fakegoogle"
)

// testApp is the real app running against the fake Google.
type testApp struct {
	t     *testing.T
	fake  *fakegoogle.Server
	base  string
	token string
}

// call sends one request to the app's API and checks the status.
func (a *testApp) call(method, path string, body any, want int, out any) {
	a.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, a.base+path, rdr)
	req.Header.Set("Authorization", "Bearer "+a.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		a.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		a.t.Fatalf("%s %s = %d, want %d: %s", method, path, resp.StatusCode, want, b)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			a.t.Fatalf("%s %s: %v: %s", method, path, err, b)
		}
	}
}

// startApp runs the app on a fresh data folder and signs in through the fake Google.
func startApp(t *testing.T) *testApp {
	t.Helper()
	fake := fakegoogle.New()
	gsrv := httptest.NewServer(fake.Handler())
	t.Cleanup(gsrv.Close)
	t.Setenv("AUTOEMAILER_FAKE_GOOGLE", gsrv.URL)

	ctx, stop := context.WithCancel(context.Background())
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, stop, slog.New(slog.NewTextHandler(io.Discard, nil)), t.TempDir(), time.Minute, ready)
	}()
	t.Cleanup(func() {
		stop()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Error("the app did not stop")
		}
	})

	var appURL string
	select {
	case appURL = <-ready:
	case err := <-done:
		t.Fatalf("app stopped at start: %v", err)
	case <-time.After(20 * time.Second):
		t.Fatal("app did not start")
	}
	u, _ := url.Parse(appURL)
	a := &testApp{t: t, fake: fake, base: "http://" + u.Host, token: strings.TrimPrefix(u.Fragment, "token=")}

	// Sign in: the app gives a Google address, the fake approves at once and sends the browser back.
	var start struct{ URL string }
	a.call("POST", "/api/auth/start", nil, 200, &start)
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r1, err := noFollow.Get(start.URL)
	if err != nil || r1.StatusCode != 302 {
		t.Fatalf("fake consent screen: %v %v", err, r1)
	}
	cb, _ := r1.Location()
	r2, err := http.Get(cb.String())
	if err != nil || r2.StatusCode != 200 {
		t.Fatalf("sign-in callback: %v %v", err, r2)
	}
	r2.Body.Close()
	return a
}

// addForm adds a form to the fake and to the app, and returns the app's id for it.
func (a *testApp) addForm(googleID, title string, questions ...string) (id int64, recipientQ string) {
	a.t.Helper()
	a.fake.AddForm(googleID, title, questions...)
	var form struct {
		ID         int64
		RecipientQ string `json:"recipientQuestionId"`
	}
	a.call("POST", "/api/forms", map[string]string{"link": googleID}, 201, &form)
	return form.ID, form.RecipientQ
}

// waitForEmail waits until the fake Gmail has received n emails.
func (a *testApp) waitForEmail(n int) []fakegoogle.Sent {
	a.t.Helper()
	var sent []fakegoogle.Sent
	for i := 0; i < 200 && len(sent) < n; i++ {
		time.Sleep(100 * time.Millisecond)
		sent = a.fake.Sent()
	}
	if len(sent) != n {
		a.t.Fatalf("expected %d email(s), got %d", n, len(sent))
	}
	return sent
}

// TestWholeFlowAgainstFakeGoogle runs the real app (server, poller, sender) against the fake Google:
// sign in, add a form, switch it on, receive a response, and check the reply email was sent.
func TestWholeFlowAgainstFakeGoogle(t *testing.T) {
	a := startApp(t)
	var st struct {
		Connected bool
		Email     string
	}
	a.call("GET", "/api/status", nil, 200, &st)
	if !st.Connected || st.Email != fakegoogle.Email {
		t.Fatalf("not signed in: %+v", st)
	}

	// The app should spot the email question by itself.
	const formID = "form-id-0000000000000001"
	id, rq := a.addForm(formID, "Gender Bias Survey", "Name", "Email address", "College")
	if rq != "q2" {
		t.Fatalf("email question not found: %q", rq)
	}

	// Turn it on (forms start paused) with a personal message.
	a.call("PUT", "/api/forms/"+itoa(id), map[string]any{
		"recipientQuestionId": "q2", "paused": false,
		"subject": "Thanks, {{Name}}", "body": "Hi {{Name}} from {{College}}, we got your answers.",
	}, 200, nil)

	// Someone fills in the form. Only responses after adding are emailed.
	time.Sleep(20 * time.Millisecond)
	a.fake.Submit(formID, map[string]string{"Name": "Ana", "Email address": "ana@example.com", "College": "Engineering"})
	a.call("POST", "/api/poll", nil, 202, nil)

	m := a.waitForEmail(1)[0]
	if m.To != "ana@example.com" || m.Subject != "Thanks, Ana" || !strings.Contains(m.Text, "Hi Ana from Engineering, we got your answers.") {
		t.Fatalf("wrong email: to=%q subject=%q text=%q", m.To, m.Subject, m.Text)
	}
	if m.HasPDF {
		t.Fatal("no PDF was asked for, but one was attached")
	}

	// The activity log agrees, and polling again must not send a second copy.
	var rows []struct{ Status string }
	a.call("GET", "/api/sends?status=sent", nil, 200, &rows)
	if len(rows) != 1 {
		t.Fatalf("activity log shows %d sent emails, want 1", len(rows))
	}
	a.call("POST", "/api/poll", nil, 202, nil)
	time.Sleep(500 * time.Millisecond)
	if n := len(a.fake.Sent()); n != 1 {
		t.Fatalf("a second poll sent %d emails in total, want 1", n)
	}

	// Disconnecting tells Google to forget the app.
	a.call("POST", "/api/auth/disconnect", nil, 200, nil)
	if a.fake.Revoked() != 1 {
		t.Fatalf("revoke calls = %d, want 1", a.fake.Revoked())
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }
