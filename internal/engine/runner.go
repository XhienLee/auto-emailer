package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"time"

	"github.com/dop251/goja"

	"autoemailer/internal/plugins"
	"autoemailer/internal/store"
)

const (
	pluginTimeout  = 2 * time.Second
	maxAttachBytes = 1 << 20
	maxAttachments = 5
	maxHTTPCalls   = 5
	maxHTTPBody    = 64 << 10
	maxLogLines    = 20
	maxBodyChars   = 10000
)

// Runner runs approved plugins in a fresh sandbox for every hook call.
//
// The sandbox is a bare JavaScript engine: no files, no network and no timers except what a plugin was
// approved for. Each run stops after two seconds. A plugin that throws or times out never blocks an email:
// its changes are dropped, the error is shown on the Plugins page, and the email goes out as it was.
type Runner struct {
	Store *store.Store
	Log   *slog.Logger
	Dial  func(network, addr string) (net.Conn, error) // test hook; nil uses the safe public-only dialer
}

func NewRunner(st *store.Store, log *slog.Logger) *Runner { return &Runner{Store: st, Log: log} }

func (r *Runner) runnable() []store.Plugin {
	if r == nil {
		return nil
	}
	all, err := r.Store.Plugins()
	if err != nil {
		return nil
	}
	var out []store.Plugin
	for _, p := range all {
		if p.Runnable() {
			out = append(out, p)
		}
	}
	return out
}

func answersByTitle(j *store.Job) map[string]any {
	m := map[string]any{}
	for _, q := range j.Questions {
		m[q.Title] = j.Answers[q.ID]
	}
	return m
}

// OnResponse lets plugins react to a response. It cannot change anything.
func (r *Runner) OnResponse(j *store.Job) {
	for _, p := range r.runnable() {
		if has(p, "onResponse") {
			r.run(p, "onResponse", j, nil)
		}
	}
}

// BeforeSend lets plugins change the subject and message and add attachments. The recipient never changes.
func (r *Runner) BeforeSend(j *store.Job, pr *Prepared) {
	for _, p := range r.runnable() {
		if has(p, "beforeSend") {
			r.run(p, "beforeSend", j, pr)
		}
	}
}

// AfterSend lets plugins act once Gmail accepted the email, for example post a note to Slack.
func (r *Runner) AfterSend(j *store.Job, pr Prepared) {
	for _, p := range r.runnable() {
		if has(p, "afterSend") {
			cp := pr
			r.run(p, "afterSend", j, &cp)
		}
	}
}

func has(p store.Plugin, hook string) bool {
	for _, h := range plugins.Hooks(p.Code) {
		if h == hook {
			return true
		}
	}
	return false
}

func (r *Runner) run(p store.Plugin, hook string, j *store.Job, pr *Prepared) {
	var logs []string
	err := r.exec(p, hook, j, pr, &logs)
	msg := ""
	if err != nil {
		msg = hook + " failed: " + err.Error()
		r.Log.Warn("plugin failed", "plugin", p.ID, "hook", hook, "err", err)
	} else if len(logs) > 0 {
		msg = "log: " + strings.Join(logs, " | ")
	}
	if msg != p.LastError {
		r.Store.SetPluginError(p.ID, msg)
	}
}

func (r *Runner) exec(p store.Plugin, hook string, j *store.Job, pr *Prepared, logs *[]string) (err error) {
	code := p.Code
	vm := goja.New()
	timer := time.AfterFunc(pluginTimeout, func() { vm.Interrupt("took longer than 2 seconds") })
	defer timer.Stop()
	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("%v", rec)
		}
	}()

	_ = vm.Set("log", func(v goja.Value) {
		if len(*logs) < maxLogLines {
			s := v.String()
			if len(s) > 200 {
				s = s[:200]
			}
			*logs = append(*logs, s)
		}
	})
	calls := 0
	if hosts := plugins.Hosts(code); len(hosts) > 0 {
		_ = vm.Set("http", map[string]any{"post": func(rawURL string, data goja.Value) int {
			calls++
			if calls > maxHTTPCalls {
				panic(vm.NewGoError(errors.New("too many http calls")))
			}
			status, e := r.post(hosts, rawURL, data.Export())
			if e != nil {
				panic(vm.NewGoError(e))
			}
			return status
		}})
	}

	ctx := vm.NewObject()
	answers := map[string]any{}
	if plugins.Has(code, "read:answers") {
		answers = answersByTitle(j)
	}
	_ = ctx.Set("answers", answers)
	email := vm.NewObject()
	if pr != nil {
		_ = email.Set("to", pr.To)
		_ = email.Set("subject", pr.Msg.Subject)
		_ = email.Set("body", pr.Msg.Text)
	}
	var attached []Attachment
	if hook == "beforeSend" {
		_ = email.Set("attach", func(name, text string) {
			if !plugins.Has(code, "attach") {
				panic(vm.NewGoError(errors.New("this plugin does not have the attach permission")))
			}
			if len(attached) >= maxAttachments || len(text) > maxAttachBytes {
				panic(vm.NewGoError(errors.New("attachment too large or too many")))
			}
			attached = append(attached, Attachment{Name: name, Type: attachType(name), Data: []byte(text)})
		})
	}
	_ = ctx.Set("email", email)

	if _, err := vm.RunString(code); err != nil {
		return err
	}
	fn, ok := goja.AssertFunction(vm.Get(hook))
	if !ok {
		return errors.New("no function named " + hook)
	}
	if _, err := fn(goja.Undefined(), ctx); err != nil {
		return err
	}
	if hook != "beforeSend" || pr == nil {
		return nil
	}
	// Apply results only after the hook finished cleanly, so a failure changes nothing.
	if plugins.Has(code, "modify:email") {
		if s, ok := email.Get("subject").Export().(string); ok {
			if s = CleanHeader(s); s != "" {
				pr.Msg.Subject, pr.Subject = s, s
			}
		}
		if b, ok := email.Get("body").Export().(string); ok && b != pr.Msg.Text {
			if b = CleanText(b); strings.TrimSpace(b) != "" && len([]rune(b)) <= maxBodyChars {
				pr.Msg.Text = b
				pr.Msg.HTML = `<div style="font-family:Arial,Helvetica,sans-serif;font-size:15px;line-height:1.5">` + HTMLText(b) + `</div>`
			}
		}
	}
	pr.Msg.Attach = append(pr.Msg.Attach, attached...)
	return nil
}

func attachType(name string) string {
	n := strings.ToLower(name)
	switch {
	case strings.HasSuffix(n, ".csv"):
		return "text/csv; charset=utf-8"
	case strings.HasSuffix(n, ".ics"):
		return "text/calendar; charset=utf-8"
	case strings.HasSuffix(n, ".txt"):
		return "text/plain; charset=utf-8"
	}
	return "application/octet-stream"
}

// post sends JSON to one of the hosts the plugin was approved for. HTTPS only, no redirects, public
// addresses only, five seconds, small bodies.
func (r *Runner) post(hosts []string, rawURL string, data any) (int, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return 0, errors.New("only https addresses are allowed")
	}
	allowed := false
	for _, h := range hosts {
		allowed = allowed || strings.EqualFold(u.Hostname(), h)
	}
	if !allowed || u.Port() != "" && u.Port() != "443" {
		return 0, errors.New("this plugin was not approved to contact " + u.Host)
	}
	body, err := json.Marshal(data)
	if err != nil || len(body) > maxHTTPBody {
		return 0, errors.New("the data is too large or cannot be sent")
	}
	dial := r.Dial
	tr := &http.Transport{DisableKeepAlives: true, Proxy: nil}
	if dial != nil {
		tr.Dial = dial
	} else {
		tr.DialContext = (&net.Dialer{Timeout: 4 * time.Second, Control: publicOnly}).DialContext
	}
	c := &http.Client{Timeout: 5 * time.Second, Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return 0, errors.New("the request failed")
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	return resp.StatusCode, nil
}

// publicOnly refuses connections to loopback, private, link-local and other non-public addresses, so an
// approved plugin cannot reach services on this computer or the home network.
func publicOnly(network, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return errors.New("address not allowed")
	}
	return nil
}
