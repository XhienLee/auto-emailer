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

// TestWholeFlowAgainstFakeGoogle runs the real app (server, poller, sender) against the fake Google:
// sign in, add a form, switch it on, receive a response, and check the reply email was sent.
func TestWholeFlowAgainstFakeGoogle(t *testing.T) {
	fake := fakegoogle.New()
	gsrv := httptest.NewServer(fake.Handler())
	defer gsrv.Close()
	t.Setenv("AUTOEMAILER_FAKE_GOOGLE", gsrv.URL)
	const formID = "form-id-0000000000000001"
	fake.AddForm(formID, "Gender Bias Survey", "Name", "Email address", "College")

	ctx, stop := context.WithCancel(context.Background())
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, stop, slog.New(slog.NewTextHandler(io.Discard, nil)), t.TempDir(), time.Minute, ready)
	}()
	defer func() {
		stop()
		select {
		case <-done:
		case <-time.After(15 * time.Second):
			t.Error("the app did not stop")
		}
	}()

	var appURL string
	select {
	case appURL = <-ready:
	case err := <-done:
		t.Fatalf("app stopped at start: %v", err)
	case <-time.After(20 * time.Second):
		t.Fatal("app did not start")
	}
	u, _ := url.Parse(appURL)
	base := "http://" + u.Host
	token := strings.TrimPrefix(u.Fragment, "token=")

	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	call := func(method, path string, body any, want int, out any) {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rdr = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, base+path, rdr)
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want {
			t.Fatalf("%s %s = %d, want %d: %s", method, path, resp.StatusCode, want, b)
		}
		if out != nil {
			if err := json.Unmarshal(b, out); err != nil {
				t.Fatalf("%s %s: %v: %s", method, path, err, b)
			}
		}
	}

	// 1. Sign in: the app gives a Google address, the fake approves at once and sends the browser back.
	var start struct{ URL string }
	call("POST", "/api/auth/start", nil, 200, &start)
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
	var st struct {
		Connected bool
		Email     string
	}
	call("GET", "/api/status", nil, 200, &st)
	if !st.Connected || st.Email != fakegoogle.Email {
		t.Fatalf("not signed in: %+v", st)
	}

	// 2. Add the form. The app should spot the email question by itself.
	var form struct {
		ID         int64
		RecipientQ string `json:"recipientQuestionId"`
		Ready      bool
	}
	call("POST", "/api/forms", map[string]string{"link": formID}, 201, &form)
	if !form.Ready || form.RecipientQ != "q2" {
		t.Fatalf("email question not found: %+v", form)
	}

	// 3. Turn it on (forms start paused) with a personal message.
	call("PUT", "/api/forms/"+itoa(form.ID), map[string]any{
		"recipientQuestionId": "q2", "paused": false,
		"subject": "Thanks, {{Name}}", "body": "Hi {{Name}} from {{College}}, we got your answers.",
	}, 200, nil)

	// 4. Someone fills in the form. Only responses after adding are emailed.
	time.Sleep(20 * time.Millisecond)
	fake.Submit(formID, map[string]string{"Name": "Ana", "Email address": "ana@example.com", "College": "Engineering"})
	call("POST", "/api/poll", nil, 202, nil)

	// 5. The reply must reach the fake Gmail.
	var sent []fakegoogle.Sent
	for i := 0; i < 100 && len(sent) == 0; i++ {
		time.Sleep(100 * time.Millisecond)
		sent = fake.Sent()
	}
	if len(sent) != 1 {
		t.Fatalf("expected 1 email, got %d", len(sent))
	}
	m := sent[0]
	if m.To != "ana@example.com" || m.Subject != "Thanks, Ana" || !strings.Contains(m.Text, "Hi Ana from Engineering, we got your answers.") {
		t.Fatalf("wrong email: to=%q subject=%q text=%q", m.To, m.Subject, m.Text)
	}

	// 6. The activity log agrees, and polling again must not send a second copy.
	var rows []struct{ Status string }
	call("GET", "/api/sends?status=sent", nil, 200, &rows)
	if len(rows) != 1 {
		t.Fatalf("activity log shows %d sent emails, want 1", len(rows))
	}
	call("POST", "/api/poll", nil, 202, nil)
	time.Sleep(500 * time.Millisecond)
	if n := len(fake.Sent()); n != 1 {
		t.Fatalf("a second poll sent %d emails in total, want 1", n)
	}

	// 7. Disconnecting tells Google to forget the app.
	call("POST", "/api/auth/disconnect", nil, 200, nil)
	if fake.Revoked() != 1 {
		t.Fatalf("revoke calls = %d, want 1", fake.Revoked())
	}
}

func itoa(n int64) string { b, _ := json.Marshal(n); return string(b) }
