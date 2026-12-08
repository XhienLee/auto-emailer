package engine

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"autoemailer/internal/google"
	"autoemailer/internal/store"
)

// Monitor records the result of each check and tells the owner when one goes down or recovers.
type Monitor struct {
	Store *store.Store
	Sess  *google.Session
	Log   *slog.Logger
	now   func() time.Time
}

func NewMonitor(st *store.Store, sess *google.Session, log *slog.Logger) *Monitor {
	return &Monitor{Store: st, Sess: sess, Log: log, now: time.Now}
}

// Report is safe to call on a nil Monitor, so the poller and worker work without one in tests.
func (m *Monitor) Report(check string, ok bool, detail string) {
	if m == nil {
		return
	}
	ev, err := m.Store.Record(check, ok, detail, m.now())
	if err != nil {
		m.Log.Error("record health", "check", check, "err", err)
		return
	}
	if ev.Kind != "" {
		go m.alert(ev)
	}
}

// Run checks sign-in and the database every five minutes. Forms and sending are reported as they happen.
func (m *Monitor) Run(ctx context.Context) {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		m.CheckNow()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (m *Monitor) CheckNow() {
	switch {
	case !m.Sess.Connected():
		// Not signed in at all is a setup state, not a failure, so nothing is recorded.
	case m.Sess.NeedsReauth():
		m.Report(store.CheckSignin, false, "Google access expired or was removed. Reconnect Google.")
	default:
		m.Report(store.CheckSignin, true, "")
	}
	if err := m.Store.Ping(); err != nil {
		m.Report(store.CheckData, false, "The database on this computer did not answer.")
	} else {
		m.Report(store.CheckData, true, "")
	}
}

var CheckLabels = map[string]string{
	store.CheckSignin: "Google sign-in", store.CheckForms: "Reading your form",
	store.CheckSend: "Sending email", store.CheckData: "Saved data",
}

// AlertMessage builds the alert email. It is plain text only.
func AlertMessage(from, to string, ev store.Event, now time.Time) Message {
	label := CheckLabels[ev.Check]
	subject, text := "Auto Emailer: "+label+" is down", label+" stopped working.\n\n"+ev.Detail+"\n"
	if ev.Kind == "up" {
		subject = "Auto Emailer: " + label + " is back"
		text = fmt.Sprintf("%s is working again after %s.\n", label, ev.Duration.Round(time.Minute))
	}
	if ev.Kind == "test" {
		subject, text = "Auto Emailer: test alert", "This is a test alert. If you can read it, alerts reach you.\n"
	}
	return Message{From: from, To: to, Subject: subject, Text: text, Date: now, MessageID: NewMessageID(from)}
}

// SendAlert emails the owner's chosen alert address. If Gmail is what broke, this fails and the problem is
// still shown on the Health page and in the sidebar.
func (m *Monitor) SendAlert(ctx context.Context, ev store.Event) error {
	to := m.Store.Setting("alert_email")
	if to == "" {
		return nil
	}
	raw, err := BuildMIME(AlertMessage(m.Sess.Email(), to, ev, m.now()))
	if err != nil {
		return err
	}
	hc, err := m.Sess.Client()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, err = google.SendRaw(ctx, hc, raw)
	return err
}

func (m *Monitor) alert(ev store.Event) {
	if err := m.SendAlert(context.Background(), ev); err != nil {
		m.Log.Warn("could not send alert", "check", ev.Check, "err", err)
	}
}
