package engine

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"autoemailer/internal/google"
	"autoemailer/internal/store"
)

type PollState struct {
	LastCheck int64
	Err       string
}

// Poller asks Google for new responses on a timer and queues one email per new response.
type Poller struct {
	Store    *store.Store
	Sess     *google.Session
	Log      *slog.Logger
	Interval time.Duration
	OnNew    func() // called when new responses were queued
	Mon      *Monitor

	kick  chan struct{}
	mu    sync.Mutex
	state map[int64]PollState
}

func NewPoller(st *store.Store, sess *google.Session, log *slog.Logger, interval time.Duration) *Poller {
	return &Poller{Store: st, Sess: sess, Log: log, Interval: interval, kick: make(chan struct{}, 1), state: map[int64]PollState{}}
}

// Kick asks for an immediate check ("Check now").
func (p *Poller) Kick() {
	select {
	case p.kick <- struct{}{}:
	default:
	}
}

func (p *Poller) State(formID int64) PollState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state[formID]
}

func (p *Poller) setState(id int64, s PollState) {
	p.mu.Lock()
	p.state[id] = s
	p.mu.Unlock()
}

func (p *Poller) Run(ctx context.Context) {
	t := time.NewTicker(p.Interval)
	defer t.Stop()
	p.PollOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-p.kick:
		}
		p.PollOnce(ctx)
	}
}

func (p *Poller) PollOnce(ctx context.Context) {
	if p.Store.Setting("paused") == "1" || !p.Sess.Connected() || p.Sess.NeedsReauth() {
		return
	}
	forms, err := p.Store.Forms()
	if err != nil {
		p.Log.Error("list forms", "err", err)
		return
	}
	for i := range forms {
		f := &forms[i]
		if f.Paused || f.RecipientQ == "" {
			continue
		}
		p.pollForm(ctx, f)
	}
}

func (p *Poller) pollForm(ctx context.Context, f *store.Form) {
	now := time.Now().Unix()
	hc, err := p.Sess.Client()
	if err != nil {
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	rs, err := google.ListResponses(cctx, hc, f.GoogleID, f.Checkpoint)
	if err != nil {
		if google.IsReauth(err) || google.KindOf(err) == google.Reauth {
			p.Sess.FlagReauth()
		}
		p.setState(f.ID, PollState{LastCheck: now, Err: google.Friendly(err)})
		if google.KindOf(err) == google.Reauth {
			p.Mon.Report(store.CheckSignin, false, google.Friendly(err))
		} else {
			p.Mon.Report(store.CheckForms, false, google.Friendly(err))
		}
		p.Log.Warn("poll failed", "form", f.ID, "kind", google.KindOf(err))
		return
	}
	in := make([]store.Incoming, 0, len(rs))
	checkpoint := ""
	for _, r := range rs {
		a := r.Answers
		if r.Respondent != "" {
			a[store.RespondentKey] = r.Respondent
		}
		in = append(in, store.Incoming{ID: r.ID, SubmittedRaw: r.SubmittedRaw, Answers: a})
		checkpoint = r.SubmittedRaw // list is sorted oldest first, so the last one is the newest
	}
	n, err := p.Store.IngestResponses(f.ID, in, checkpoint)
	if err != nil {
		p.setState(f.ID, PollState{LastCheck: now, Err: "Could not save new responses."})
		p.Log.Error("ingest", "form", f.ID, "err", err)
		return
	}
	p.setState(f.ID, PollState{LastCheck: now})
	p.Mon.Report(store.CheckForms, true, "")
	if n > 0 && p.OnNew != nil {
		p.OnNew()
	}
}
