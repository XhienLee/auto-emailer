package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func addForm(t *testing.T, s *Store) *Form {
	t.Helper()
	f := &Form{GoogleID: "gid-1", Title: "Workshop", RecipientQ: "q-email", Checkpoint: "2026-12-01T00:00:00Z",
		Questions: []Question{{ID: "q-name", Title: "Name"}, {ID: "q-email", Title: "Email"}}, Subject: "Hi", Body: "Body"}
	if err := s.AddForm(f); err != nil {
		t.Fatal(err)
	}
	return f
}

func TestAddFormRejectsDuplicates(t *testing.T) {
	s := newStore(t)
	addForm(t, s)
	err := s.AddForm(&Form{GoogleID: "gid-1", Title: "Again", Questions: []Question{}, Subject: "x", Body: "y"})
	if !errors.Is(err, ErrDuplicate) {
		t.Fatalf("want ErrDuplicate, got %v", err)
	}
}

func TestIngestDedupesAndQueuesOneSendPerResponse(t *testing.T) {
	s := newStore(t)
	f := addForm(t, s)
	in := []Incoming{{ID: "r1", SubmittedRaw: "2026-12-02T10:00:00Z", Answers: map[string]string{"q-email": "a@b.com"}}}

	n, err := s.IngestResponses(f.ID, in, "2026-12-02T10:00:00Z")
	if err != nil || n != 1 {
		t.Fatalf("first ingest: n=%d err=%v", n, err)
	}
	n, err = s.IngestResponses(f.ID, in, "2026-12-02T10:00:00Z") // same response comes back (>= filter)
	if err != nil || n != 0 {
		t.Fatalf("second ingest should add nothing: n=%d err=%v", n, err)
	}
	got, _ := s.Form(f.ID)
	if got.Checkpoint != "2026-12-02T10:00:00Z" {
		t.Fatalf("checkpoint not moved: %q", got.Checkpoint)
	}
	rows, _ := s.ListSends("", 10)
	if len(rows) != 1 || rows[0].Status != "pending" {
		t.Fatalf("want one pending send, got %+v", rows)
	}
}

func TestClaimIsExclusiveAndRespectsNextAttempt(t *testing.T) {
	s := newStore(t)
	f := addForm(t, s)
	s.IngestResponses(f.ID, []Incoming{{ID: "r1", SubmittedRaw: "x", Answers: map[string]string{}}}, "")
	now := time.Now().Unix()

	id, ok, err := s.ClaimNext(now)
	if err != nil || !ok {
		t.Fatalf("claim: ok=%v err=%v", ok, err)
	}
	if _, ok, _ := s.ClaimNext(now); ok {
		t.Fatal("the same send was claimed twice")
	}
	job, err := s.LoadJob(id)
	if err != nil || job.Attempts != 1 || job.FormTitle != "Workshop" {
		t.Fatalf("job: %+v err=%v", job, err)
	}
	if err := s.Requeue(id, now+3600, "slow down", false); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := s.ClaimNext(now); ok {
		t.Fatal("claimed before next_attempt_at")
	}
	if _, ok, _ := s.ClaimNext(now + 3601); !ok {
		t.Fatal("should be claimable after next_attempt_at")
	}
}

func TestRequeueRefundKeepsAttemptCountHonest(t *testing.T) {
	s := newStore(t)
	f := addForm(t, s)
	s.IngestResponses(f.ID, []Incoming{{ID: "r1", SubmittedRaw: "x", Answers: map[string]string{}}}, "")
	id, _, _ := s.ClaimNext(time.Now().Unix())
	s.Requeue(id, 0, "limit", true)
	job, _ := s.LoadJob(id)
	if job.Attempts != 0 {
		t.Fatalf("attempt should be refunded, got %d", job.Attempts)
	}
}

func TestRecoverInterruptedNeverResendsOnItsOwn(t *testing.T) {
	s := newStore(t)
	f := addForm(t, s)
	s.IngestResponses(f.ID, []Incoming{{ID: "r1", SubmittedRaw: "x", Answers: map[string]string{}}}, "")
	s.ClaimNext(time.Now().Unix()) // now "sending", as if the app crashed here
	n, err := s.RecoverInterrupted()
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	rows, _ := s.ListSends("failed", 10)
	if len(rows) != 1 {
		t.Fatalf("want one failed send, got %+v", rows)
	}
	if _, ok, _ := s.ClaimNext(time.Now().Unix() + 10); ok {
		t.Fatal("an interrupted send must not be picked up again automatically")
	}
}

func TestResendOnlyWorksOnFailed(t *testing.T) {
	s := newStore(t)
	f := addForm(t, s)
	s.IngestResponses(f.ID, []Incoming{{ID: "r1", SubmittedRaw: "x", Answers: map[string]string{}}}, "")
	id, _, _ := s.ClaimNext(time.Now().Unix())
	s.MarkSent(id, "gm1", "sent/x.eml", "a@b.com", "Hi")
	if ok, _ := s.Resend(id); ok {
		t.Fatal("a sent email must not be resendable")
	}
	s.MarkFailed(id, "boom", "a@b.com", "Hi")
	if ok, err := s.Resend(id); err != nil || !ok {
		t.Fatalf("failed email should be resendable: ok=%v err=%v", ok, err)
	}
}

func TestDeleteFormRemovesItsResponsesAndSends(t *testing.T) {
	s := newStore(t)
	f := addForm(t, s)
	s.IngestResponses(f.ID, []Incoming{{ID: "r1", SubmittedRaw: "x", Answers: map[string]string{}}}, "")
	if err := s.DeleteForm(f.ID); err != nil {
		t.Fatal(err)
	}
	if rows, _ := s.ListSends("", 10); len(rows) != 0 {
		t.Fatalf("sends should cascade away, got %+v", rows)
	}
}

func TestSettingsAndAccount(t *testing.T) {
	s := newStore(t)
	if s.Setting("nope") != "" {
		t.Fatal("missing setting should be empty")
	}
	s.SetAccount("me@example.com")
	if s.Account() != "me@example.com" {
		t.Fatal("account not saved")
	}
	s.ClearAccount()
	if s.Account() != "" {
		t.Fatal("account not cleared")
	}
}

func TestRulesReplaceKeepOrderAndCascade(t *testing.T) {
	s := newStore(t)
	f := addForm(t, s)
	if rs, err := s.Rules(f.ID); err != nil || rs == nil || len(rs) != 0 {
		t.Fatalf("want empty non-nil slice, got %v %v", rs, err)
	}
	in := []Rule{{QuestionID: "q1", Op: "is", Value: "a", Subject: "s1", Body: "b1"}, {QuestionID: "q1", Op: "contains", Value: "b", Subject: "s2", Body: "b2"}}
	if err := s.SetRules(f.ID, in); err != nil {
		t.Fatal(err)
	}
	if err := s.SetRules(f.ID, []Rule{in[1], in[0]}); err != nil {
		t.Fatal(err)
	}
	rs, _ := s.Rules(f.ID)
	if len(rs) != 2 || rs[0].Subject != "s2" || rs[1].Subject != "s1" {
		t.Fatalf("order not kept: %+v", rs)
	}
	if err := s.SetRules(999, nil); err != ErrNotFound {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if err := s.DeleteForm(f.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM rules`).Scan(&n)
	if n != 0 {
		t.Fatalf("rules should be deleted with the form, %d left", n)
	}
}

func TestHealthNeedsConsecutiveFailuresAndRecovers(t *testing.T) {
	s := newStore(t)
	now := time.Unix(1_700_000_000, 0)
	if ev, _ := s.Record(CheckSend, false, "boom", now); ev.Kind != "" {
		t.Fatalf("one failure must not raise an alarm, got %q", ev.Kind)
	}
	if ev, _ := s.Record(CheckSend, true, "", now); ev.Kind != "" {
		t.Fatalf("a success resets the count, got %q", ev.Kind)
	}
	s.Record(CheckSend, false, "boom", now)
	ev, _ := s.Record(CheckSend, false, "boom again", now)
	if ev.Kind != "down" || s.OpenProblems() != 1 {
		t.Fatalf("two in a row should go down: %+v open=%d", ev, s.OpenProblems())
	}
	if ev, _ := s.Record(CheckSend, false, "still", now); ev.Kind != "" {
		t.Fatal("a long outage must raise only one alarm")
	}
	ev, _ = s.Record(CheckSend, true, "", now.Add(3*time.Hour))
	if ev.Kind != "up" || ev.Duration != 3*time.Hour || s.OpenProblems() != 0 {
		t.Fatalf("recovery wrong: %+v", ev)
	}
	checks, incs, err := s.Health(now.Add(3 * time.Hour))
	if err != nil || len(incs) != 1 || incs[0].Ended == 0 || len(checks) != 4 || len(checks[2].Days) != 90 {
		t.Fatalf("snapshot wrong: %v %+v", err, incs)
	}
	if checks[2].Days[89].Pct < 0 || checks[0].Uptime != -1 {
		t.Fatalf("days wrong: today=%v signin=%v", checks[2].Days[89].Pct, checks[0].Uptime)
	}
	if _, err := s.Record("bogus", true, "", now); err == nil {
		t.Fatal("unknown check must be rejected")
	}
}

func TestPPTXDefaultsKeepAndRemoveFile(t *testing.T) {
	s := newStore(t)
	f := addForm(t, s)
	d, err := s.PPTX(f.ID)
	if err != nil || d.HasTemplate || d.Filename == "" || d.Placeholders == nil {
		t.Fatalf("defaults: %+v %v", d, err)
	}
	file := []byte("PK-fake-pptx")
	if err := s.SetPPTX(f.ID, PPTXDoc{Filename: "Cert {{Name}}", Template: file, TemplateName: "a.pptx", Placeholders: []string{"Name"}}, false); err != nil {
		t.Fatal(err)
	}
	// Changing only the settings must keep the stored file.
	if err := s.SetPPTX(f.ID, PPTXDoc{Filename: "Other"}, false); err != nil {
		t.Fatal(err)
	}
	meta, _ := s.PPTX(f.ID)
	full, _ := s.PPTXFile(f.ID)
	if !meta.HasTemplate || meta.TemplateName != "a.pptx" || meta.Filename != "Other" || len(meta.Template) != 0 || string(full.Template) != string(file) || len(full.Placeholders) != 1 {
		t.Fatalf("keep: meta=%+v full=%+v", meta, full)
	}
	if got, _ := s.Form(f.ID); !got.PDF.PPTX.HasTemplate || len(got.PDF.PPTX.Template) != 0 {
		t.Fatalf("form listing must not carry the file: %+v", got.PDF.PPTX)
	}
	if err := s.SetPPTX(f.ID, PPTXDoc{Filename: "Other"}, true); err != nil {
		t.Fatal(err)
	}
	if gone, _ := s.PPTX(f.ID); gone.HasTemplate || gone.TemplateName != "" || len(gone.Placeholders) != 0 {
		t.Fatalf("remove must clear the file: %+v", gone)
	}
	if err := s.SetPPTX(999, PPTXDoc{Filename: "x"}, false); err != ErrNotFound {
		t.Fatalf("unknown form: %v", err)
	}
}

func TestPDFDocDefaultsKeepAndRemoveLogo(t *testing.T) {
	s := newStore(t)
	f := addForm(t, s)
	if d, _ := s.PDFDoc(f.ID); d.Color != PDFColors[0] || d.HasLogo {
		t.Fatalf("defaults wrong: %+v", d)
	}
	d := PDFDoc{Filename: "F", Title: "T", Body: "B", Footer: "Z", Color: PDFColors[2], Logo: []byte{1, 2}, LogoMime: "image/png"}
	if err := s.SetPDFDoc(f.ID, d, false); err != nil {
		t.Fatal(err)
	}
	d.Logo, d.Title = nil, "T2" // saving again without a logo keeps the stored one
	if err := s.SetPDFDoc(f.ID, d, false); err != nil {
		t.Fatal(err)
	}
	got, _ := s.PDFDoc(f.ID)
	if !got.HasLogo || got.Title != "T2" || got.LogoMime != "image/png" {
		t.Fatalf("logo should be kept: %+v", got)
	}
	_ = s.SetPDFDoc(f.ID, d, true)
	if got, _ = s.PDFDoc(f.ID); got.HasLogo {
		t.Fatal("logo should be removed")
	}
	if err := s.SetPDFDoc(999, d, false); err != ErrNotFound {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestPDFModeDefaultsSwitchesAndClearsWithItsFile(t *testing.T) {
	s := newStore(t)
	f := addForm(t, s)
	if p, err := s.PDFSettings(f.ID); err != nil || p.Mode != PDFOff || p.Design.Color != PDFColors[0] || p.PPTX.HasTemplate {
		t.Fatalf("defaults: %+v %v", p, err)
	}
	if err := s.SetPDFMode(f.ID, "slides-with-typo"); err == nil {
		t.Fatal("unknown modes must be refused")
	}
	if err := s.SetPDFMode(999, PDFDesign); err != ErrNotFound {
		t.Fatalf("unknown form: %v", err)
	}
	_ = s.SetPPTX(f.ID, PPTXDoc{Filename: "F", Template: []byte("x"), TemplateName: "a.pptx"}, false)
	_ = s.SetPDFDoc(f.ID, PDFDoc{Filename: "F", Title: "T", Color: PDFColors[1]}, false)
	if err := s.SetPDFMode(f.ID, PDFPPTX); err != nil {
		t.Fatal(err)
	}
	// each option keeps its settings while another is active
	_ = s.SetPDFMode(f.ID, PDFDesign)
	p, _ := s.PDFSettings(f.ID)
	if p.Mode != PDFDesign || !p.PPTX.HasTemplate || p.Design.Title != "T" {
		t.Fatalf("settings must survive switching: %+v", p)
	}
	full, _ := s.PDFSettingsFull(f.ID)
	if string(full.PPTX.Template) != "x" || len(p.PPTX.Template) != 0 {
		t.Fatal("only the full read carries the file")
	}
	// removing the file the active mode relies on turns the mode off
	_ = s.SetPDFMode(f.ID, PDFPPTX)
	_ = s.SetPPTX(f.ID, PPTXDoc{Filename: "F"}, true)
	if m, _ := s.PDFMode(f.ID); m != PDFOff {
		t.Fatalf("mode after removing its file: %q", m)
	}
	// but another mode is left alone
	_ = s.SetPDFMode(f.ID, PDFDesign)
	_ = s.SetPPTX(f.ID, PPTXDoc{Filename: "F"}, true)
	if m, _ := s.PDFMode(f.ID); m != PDFDesign {
		t.Fatalf("design mode must stay: %q", m)
	}
}

func TestSlidesTemplateKeepsFileNameAndClearsWithMode(t *testing.T) {
	s := newStore(t)
	f := addForm(t, s)
	if d, err := s.Slides(f.ID); err != nil || d.HasTemplate || d.Own || d.Filename == "" {
		t.Fatalf("defaults: %+v %v", d, err)
	}
	if err := s.SetSlidesFilename(f.ID, "Cert {{Name}}"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSlidesTemplate(f.ID, "deck123", "My deck", true); err != nil {
		t.Fatal(err)
	}
	d, _ := s.Slides(f.ID)
	if d.SlidesID != "deck123" || d.Name != "My deck" || !d.Own || !d.HasTemplate || d.Filename != "Cert {{Name}}" {
		t.Fatalf("a new deck must keep the file name: %+v", d)
	}
	if p, _ := s.PDFSettings(f.ID); p.Slides.SlidesID != "deck123" {
		t.Fatalf("settings carry slides: %+v", p)
	}
	_ = s.SetPDFMode(f.ID, PDFSlides)
	if err := s.ClearSlidesTemplate(f.ID); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.Slides(f.ID); d.HasTemplate || d.Filename != "Cert {{Name}}" {
		t.Fatalf("unlink forgets the deck, keeps the name: %+v", d)
	}
	if m, _ := s.PDFMode(f.ID); m != PDFOff {
		t.Fatalf("mode after unlink: %q", m)
	}
	for _, err := range []error{s.SetSlidesTemplate(999, "x", "y", false), s.SetSlidesFilename(999, "x"), s.ClearSlidesTemplate(999)} {
		if err != ErrNotFound {
			t.Fatalf("unknown form: %v", err)
		}
	}
	_ = s.DeleteForm(f.ID)
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM form_slides`).Scan(&n)
	if n != 0 {
		t.Fatal("slides settings must go with the form")
	}
}

func TestResendToFixesFailedAndSkippedButNeverSent(t *testing.T) {
	s := newStore(t)
	f := addForm(t, s)
	in := []Incoming{
		{ID: "r1", SubmittedRaw: "2026-12-02T00:00:00Z", Answers: map[string]string{"q-email": "maya@gmial", "q-name": "Maya"}},
		{ID: "r2", SubmittedRaw: "2026-12-02T00:00:00Z", Answers: map[string]string{"q-email": "ok@example.com"}},
	}
	if _, err := s.IngestResponses(f.ID, in, ""); err != nil {
		t.Fatal(err)
	}
	a, _, _ := s.ClaimNext(time.Now().Unix())
	b, _, _ := s.ClaimNext(time.Now().Unix())
	_ = s.MarkSkipped(a, "The address looks wrong: maya@gmial", "maya@gmial")
	_ = s.MarkSent(b, "gm1", "x.eml", "ok@example.com", "Hi")

	if done, err := s.ResendTo(b, "other@example.com"); err != nil || done {
		t.Fatalf("a sent email must never be sent again: %v %v", done, err)
	}
	if done, err := s.ResendTo(a, "maya@gmail.com"); err != nil || !done {
		t.Fatalf("skipped email should be fixable: %v %v", done, err)
	}
	job, _ := s.LoadJob(a)
	if job.ToOverride != "maya@gmail.com" || job.Answers["q-email"] != "maya@gmial" {
		t.Fatalf("the override is used for this send only; the answer must stay as given: %+v", job)
	}
	rows, _ := s.ListSends("pending", 10)
	if len(rows) != 1 || rows[0].To != "maya@gmail.com" || rows[0].FixedFrom != "maya@gmial" || rows[0].Error != "" {
		t.Fatalf("pending row: %+v", rows)
	}
	// fixing twice keeps the very first address as the one that was replaced
	_ = s.MarkFailed(a, "Gmail refused it", "maya@gmail.com", "Hi")
	if done, _ := s.ResendTo(a, "maya@gmail.co"); !done {
		t.Fatal("failed email should be fixable")
	}
	rows, _ = s.ListSends("pending", 10)
	if rows[0].FixedFrom != "maya@gmial" || rows[0].To != "maya@gmail.co" {
		t.Fatalf("second fix: %+v", rows)
	}
	if done, _ := s.ResendTo(999, "a@b.co"); done {
		t.Fatal("unknown send")
	}
}

func TestOpenAddsNewColumnsToAnOlderDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// the sends table exactly as the first versions made it
	_, err = old.Exec(`CREATE TABLE sends(id INTEGER PRIMARY KEY, response_id INTEGER NOT NULL UNIQUE, to_addr TEXT NOT NULL DEFAULT '',
		subject TEXT NOT NULL DEFAULT '', status TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0, next_attempt_at INTEGER NOT NULL DEFAULT 0,
		error TEXT NOT NULL DEFAULT '', gmail_msg_id TEXT NOT NULL DEFAULT '', eml_path TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
		INSERT INTO sends(id,response_id,status,created_at,updated_at) VALUES(1,1,'failed',1,1);`)
	if err != nil {
		t.Fatal(err)
	}
	old.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatalf("opening an older database: %v", err)
	}
	defer s.Close()
	if err := s.db.QueryRow(`SELECT to_override, to_original FROM sends WHERE id=1`).Scan(new(string), new(string)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s2, err := Open(path); err != nil { // opening twice must be harmless
		t.Fatal(err)
	} else {
		s2.Close()
	}
}
