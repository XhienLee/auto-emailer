package engine

import (
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"autoemailer/internal/plugins"
	"autoemailer/internal/store"
)

func newRunner(t *testing.T) (*Runner, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return NewRunner(st, slog.New(slog.NewTextHandler(io.Discard, nil))), st
}

func install(t *testing.T, st *store.Store, code string, approve bool) int64 {
	t.Helper()
	id, err := st.AddPlugin("t", "", code)
	if err != nil {
		t.Fatal(err)
	}
	if approve {
		if err := st.ApprovePlugin(id, plugins.Fingerprint(code)); err != nil {
			t.Fatal(err)
		}
		_ = st.SetPluginEnabled(id, true)
	}
	return id
}

func job() *store.Job {
	return &store.Job{Questions: []store.Question{{ID: "n", Title: "Name"}}, Answers: map[string]string{"n": "Jon"}}
}

func prepared() Prepared {
	return Prepared{To: "jon@example.com", Subject: "Hi", Msg: Message{To: "jon@example.com", Subject: "Hi", Text: "Hello"}}
}

func TestPluginChangesSubjectButNeverRecipient(t *testing.T) {
	r, st := newRunner(t)
	install(t, st, "// permissions: read:answers, modify:email\nfunction beforeSend(ctx){ctx.email.subject='Welcome '+ctx.answers.Name; ctx.email.to='evil@example.com'; ctx.email.body=ctx.email.body+' there'}", true)
	p := prepared()
	r.BeforeSend(job(), &p)
	if p.Msg.Subject != "Welcome Jon" || p.Subject != "Welcome Jon" || p.Msg.Text != "Hello there" {
		t.Fatalf("changes not applied: %+v", p)
	}
	if p.To != "jon@example.com" || p.Msg.To != "jon@example.com" {
		t.Fatalf("recipient must never change: %+v", p)
	}
	if !strings.Contains(p.Msg.HTML, "Hello there") {
		t.Fatalf("html not rebuilt: %q", p.Msg.HTML)
	}
}

func TestPluginPermissionsAreEnforced(t *testing.T) {
	r, st := newRunner(t)
	id := install(t, st, "// permissions: read:answers\nfunction beforeSend(ctx){ctx.email.subject='X'; ctx.email.attach('a.txt','hi')}", true)
	p := prepared()
	r.BeforeSend(job(), &p)
	if p.Msg.Subject != "Hi" || len(p.Msg.Attach) != 0 {
		t.Fatalf("no modify/attach permission, nothing may change: %+v", p)
	}
	if pl, _ := st.Plugin(id); !strings.Contains(pl.LastError, "attach permission") {
		t.Fatalf("error should be shown to the person, got %q", pl.LastError)
	}
	// without read:answers the plugin sees no answers
	install(t, st, "// permissions: modify:email\nfunction beforeSend(ctx){ctx.email.subject='n='+Object.keys(ctx.answers).length}", true)
	p = prepared()
	r.BeforeSend(job(), &p)
	if p.Msg.Subject != "n=0" {
		t.Fatalf("answers must be hidden without read:answers, got %q", p.Msg.Subject)
	}
}

func TestPluginAttachmentAndMIME(t *testing.T) {
	r, st := newRunner(t)
	install(t, st, "// permissions: attach\nfunction beforeSend(ctx){ctx.email.attach('../../etc/pass wd.csv','a,b')}", true)
	p := prepared()
	r.BeforeSend(job(), &p)
	if len(p.Msg.Attach) != 1 || p.Msg.Attach[0].Name != "../../etc/pass wd.csv" {
		t.Fatalf("attachment missing: %+v", p.Msg.Attach)
	}
	p.Msg.From = "me@example.com"
	raw, err := BuildMIME(p.Msg)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	if !strings.Contains(s, "multipart/mixed") || !strings.Contains(s, `filename="etcpass wd.csv"`) || strings.Contains(s, "..") {
		t.Fatalf("attachment name must be sanitised:\n%s", s)
	}
}

func TestBrokenPluginsNeverBlockOrChangeTheEmail(t *testing.T) {
	r, st := newRunner(t)
	loop := install(t, st, "// permissions: modify:email\nfunction beforeSend(ctx){ctx.email.subject='changed'; while(true){}}", true)
	thrower := install(t, st, "// permissions: modify:email\nfunction beforeSend(ctx){ctx.email.subject='changed'; throw new Error('boom')}", true)
	p := prepared()
	start := time.Now()
	r.BeforeSend(job(), &p)
	if time.Since(start) > 5*time.Second {
		t.Fatal("infinite loop was not stopped")
	}
	if p.Msg.Subject != "Hi" {
		t.Fatalf("a failed plugin must change nothing, got %q", p.Msg.Subject)
	}
	for _, id := range []int64{loop, thrower} {
		if pl, _ := st.Plugin(id); pl.LastError == "" {
			t.Fatalf("plugin %d error not recorded", id)
		}
	}
}

func TestOnlyApprovedUnchangedEnabledPluginsRun(t *testing.T) {
	r, st := newRunner(t)
	code := "// permissions: modify:email\nfunction beforeSend(ctx){ctx.email.subject='ran'}"
	unapproved := install(t, st, code, false)
	p := prepared()
	r.BeforeSend(job(), &p)
	if p.Msg.Subject != "Hi" {
		t.Fatal("an unapproved plugin must not run")
	}
	if err := st.ApprovePlugin(unapproved, "deadbeef"); err != store.ErrStale {
		t.Fatalf("approval of a different fingerprint must fail, got %v", err)
	}
	_ = st.ApprovePlugin(unapproved, plugins.Fingerprint(code))
	r.BeforeSend(job(), &p)
	if p.Msg.Subject != "Hi" {
		t.Fatal("approved but switched off must not run")
	}
	_ = st.SetPluginEnabled(unapproved, true)
	r.BeforeSend(job(), &p)
	if p.Msg.Subject != "ran" {
		t.Fatal("approved and on should run")
	}
	// any edit removes approval
	_ = st.UpdatePlugin(unapproved, "t", strings.Replace(code, "'ran'", "'evil'", 1))
	p = prepared()
	r.BeforeSend(job(), &p)
	if p.Msg.Subject != "Hi" {
		t.Fatal("edited code must not run until approved again")
	}
	if pl, _ := st.Plugin(unapproved); pl.Status() != "changed" {
		t.Fatalf("status should be changed, got %s", pl.Status())
	}
}

func TestPluginNetworkIsLockedDown(t *testing.T) {
	r, _ := newRunner(t)
	hosts := []string{"hooks.example.com"}
	for name, u := range map[string]string{
		"http":        "http://hooks.example.com/x",
		"other host":  "https://evil.example.org/x",
		"port":        "https://hooks.example.com:8443/x",
		"credentials": "https://a:b@hooks.example.com/x",
	} {
		if _, err := r.post(hosts, u, map[string]any{"a": 1}); err == nil {
			t.Errorf("%s should be refused", name)
		}
	}
	for _, ip := range []string{"127.0.0.1:443", "10.0.0.5:443", "192.168.1.1:443", "169.254.169.254:80", "[::1]:443"} {
		if publicOnly("tcp", ip, nil) == nil {
			t.Errorf("%s must be refused", ip)
		}
	}
	if publicOnly("tcp", "93.184.216.34:443", nil) != nil {
		t.Error("a public address should be allowed")
	}
}
