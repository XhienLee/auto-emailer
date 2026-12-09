package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"autoemailer/internal/google"
	"autoemailer/internal/store"
)

// Worker takes pending sends one at a time, sends them through Gmail and records the outcome.
// Delivery is at-least-once: if the app stops after Gmail accepts a message but before the result is saved,
// the send is marked failed on the next start (see Store.RecoverInterrupted) instead of being retried blindly.
type Worker struct {
	Store   *store.Store
	Sess    *google.Session
	DataDir string
	Log     *slog.Logger
	Mon     *Monitor
	Plugins *Runner

	wake chan struct{}
	now  func() time.Time
}

func NewWorker(st *store.Store, sess *google.Session, dataDir string, log *slog.Logger) *Worker {
	return &Worker{Store: st, Sess: sess, DataDir: dataDir, Log: log, wake: make(chan struct{}, 1), now: time.Now}
}

// Notify wakes the worker immediately (new responses, a resend, or reconnecting Google).
func (w *Worker) Notify() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *Worker) Run(ctx context.Context) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		w.drain(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-w.wake:
		}
	}
}

// DailyLimit is the editable daily cap (setting "daily_limit", default 500).
func (w *Worker) DailyLimit() int {
	n, err := strconv.Atoi(w.Store.Setting("daily_limit"))
	if err != nil || n < 1 {
		return 500
	}
	return n
}

func startOfDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

func (w *Worker) drain(ctx context.Context) {
	for ctx.Err() == nil {
		if w.Store.Setting("paused") == "1" || !w.Sess.Connected() || w.Sess.NeedsReauth() {
			return
		}
		id, ok, err := w.Store.ClaimNext(w.now().Unix())
		if err != nil {
			w.Log.Error("claim failed", "err", err)
			return
		}
		if !ok {
			return
		}
		w.process(ctx, id)
	}
}

func (w *Worker) process(ctx context.Context, id int64) {
	now := w.now()
	job, err := w.Store.LoadJob(id)
	if err != nil {
		_ = w.Store.MarkFailed(id, "Could not read this response from the database.", "", "")
		w.Log.Error("load job", "send", id, "err", err)
		return
	}
	p, skip := Prepare(job, w.Sess.Email(), now)
	if skip != "" {
		_ = w.Store.MarkSkipped(id, skip, p.To)
		return
	}
	if job.Attempts <= 1 {
		w.Plugins.OnResponse(job) // only on the first try, not on retries
	}
	w.Plugins.BeforeSend(job, &p)

	sent, err := w.Store.SentSince(startOfDay(now).Unix())
	if err == nil && sent >= w.DailyLimit() {
		next := startOfDay(now).Add(24*time.Hour + time.Minute).Unix()
		_ = w.Store.Requeue(id, next, "Daily sending limit reached. Will send tomorrow.", true)
		return
	}

	if job.PPTX.Enabled {
		pctx, cancelPDF := context.WithTimeout(ctx, 2*time.Minute)
		att, perr := MakePPTXPDF(pctx, w.DataDir, job.PPTX, job.Questions, job.Answers)
		cancelPDF()
		if perr != nil {
			w.pdfFailed(job, perr, p, now)
			return
		}
		p.Msg.Attach = append(p.Msg.Attach, att)
	}
	raw, err := BuildMIME(p.Msg)
	if err != nil {
		_ = w.Store.MarkFailed(id, "Could not build the email: "+err.Error(), p.To, p.Subject)
		return
	}
	hc, err := w.Sess.Client()
	if err != nil {
		_ = w.Store.Requeue(id, now.Add(10*time.Minute).Unix(), google.Friendly(err), true)
		return
	}

	sctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	gid, err := google.SendRaw(sctx, hc, raw)
	cancel()
	if err != nil {
		w.sendFailed(job, err, p, now)
		return
	}
	w.Mon.Report(store.CheckSend, true, "")
	path := w.saveEML(id, raw, now)
	if err := w.Store.MarkSent(id, gid, path, p.To, p.Subject); err != nil {
		w.Log.Error("email sent but could not record it", "send", id, "err", err)
	}
	w.Plugins.AfterSend(job, p)
}

func (w *Worker) sendFailed(job *store.Job, err error, p Prepared, now time.Time) {
	msg := google.Friendly(err)
	switch google.KindOf(err) {
	case google.Reauth:
		w.Sess.FlagReauth()
		w.Mon.Report(store.CheckSignin, false, msg)
		_ = w.Store.Requeue(job.SendID, now.Add(10*time.Minute).Unix(), msg, true)
	case google.Permanent:
		_ = w.Store.MarkFailed(job.SendID, msg, p.To, p.Subject)
	default:
		w.Mon.Report(store.CheckSend, false, msg)
		if job.Attempts >= MaxAttempts {
			_ = w.Store.MarkFailed(job.SendID, fmt.Sprintf("Gave up after %d tries. %s", job.Attempts, msg), p.To, p.Subject)
			return
		}
		_ = w.Store.Requeue(job.SendID, now.Add(Backoff(job.Attempts)).Unix(), msg, false)
	}
	w.Log.Warn("send failed", "send", job.SendID, "kind", google.KindOf(err))
}

// FriendlyPDF explains a failure of the PDF step in one plain sentence.
func FriendlyPDF(err error) string {
	switch {
	case errors.Is(err, ErrNoOffice):
		return "Making the PDF needs LibreOffice (free) on this computer. Install it, then press Resend."
	case errors.Is(err, context.DeadlineExceeded):
		return "Making the PDF took too long. Trying again later."
	}
	return "Could not make the PDF: " + err.Error()
}

// pdfFailed handles a failure while making the PDF. An email that should carry a PDF is never sent without it.
func (w *Worker) pdfFailed(job *store.Job, err error, p Prepared, now time.Time) {
	msg := FriendlyPDF(err)
	permanent := errors.Is(err, ErrNoOffice) || job.Attempts >= MaxAttempts
	if permanent {
		if job.Attempts >= MaxAttempts && !errors.Is(err, ErrNoOffice) {
			msg = fmt.Sprintf("Gave up after %d tries. %s", job.Attempts, msg)
		}
		_ = w.Store.MarkFailed(job.SendID, msg, p.To, p.Subject)
	} else {
		_ = w.Store.Requeue(job.SendID, now.Add(Backoff(job.Attempts)).Unix(), msg, false)
	}
	w.Log.Warn("pdf failed", "send", job.SendID, "err", err)
}

// saveEML keeps a copy of every sent email at sent/YYYY-MM/<id>.eml. The file name is made from numbers only.
func (w *Worker) saveEML(id int64, raw []byte, now time.Time) string {
	rel := filepath.Join("sent", now.Format("2006-01"), strconv.FormatInt(id, 10)+".eml")
	full := filepath.Join(w.DataDir, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		w.Log.Error("create sent folder", "err", err)
		return ""
	}
	if err := os.WriteFile(full, raw, 0o600); err != nil {
		w.Log.Error("save eml", "err", err)
		return ""
	}
	return rel
}
