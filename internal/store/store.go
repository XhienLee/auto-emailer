// Package store is the SQLite database: forms, templates, responses and the send queue.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver, no C compiler needed
)

// RespondentKey is the answers_json key that holds the respondent's email
// when the form is set to collect email addresses.
const RespondentKey = "__respondent__"

var (
	ErrNotFound  = errors.New("not found")
	ErrDuplicate = errors.New("already exists")
)

type Question struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type Form struct {
	ID         int64       `json:"id"`
	GoogleID   string      `json:"-"`
	Title      string      `json:"title"`
	RecipientQ string      `json:"recipientQuestionId"`
	Checkpoint string      `json:"-"`
	Paused     bool        `json:"paused"`
	Questions  []Question  `json:"questions"`
	Subject    string      `json:"subject"`
	Body       string      `json:"body"`
	Rules      []Rule      `json:"rules"`
	PDF        PDFSettings `json:"pdf"`
}

// Rule sends a different email when one answer matches. Rules run in order and the first match wins;
// a response that matches none gets the form's main email.
type Rule struct {
	ID         int64  `json:"id"`
	QuestionID string `json:"questionId"`
	Op         string `json:"op"` // is, isnot, contains
	Value      string `json:"value"`
	Subject    string `json:"subject"`
	Body       string `json:"body"`
}

// Incoming is one new response fetched from Google.
type Incoming struct {
	ID           string
	SubmittedRaw string
	Answers      map[string]string // question id -> text
}

// Job is everything the worker needs to send one email.
type Job struct {
	SendID     int64
	Attempts   int
	FormID     int64
	FormTitle  string
	RecipientQ string
	Questions  []Question
	Subject    string
	Body       string
	Rules      []Rule
	PDF        PDFSettings
	Answers    map[string]string
	ToOverride string // an address the person typed in Activity to replace the one in the answers
}

type SendRow struct {
	ID        int64  `json:"id"`
	Form      string `json:"form"`
	To        string `json:"to"`
	Subject   string `json:"subject"`
	Status    string `json:"status"`
	Error     string `json:"error"`
	Attempts  int    `json:"attempts"`
	UpdatedAt int64  `json:"updatedAt"`
	FixedFrom string `json:"fixedFrom,omitempty"` // the address that was replaced, when one was
}

type Store struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS settings(k TEXT PRIMARY KEY, v TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS forms(
  id INTEGER PRIMARY KEY,
  google_form_id TEXT NOT NULL UNIQUE,
  title TEXT NOT NULL,
  recipient_question_id TEXT NOT NULL DEFAULT '',
  checkpoint TEXT NOT NULL DEFAULT '',
  paused INTEGER NOT NULL DEFAULT 0,
  questions_json TEXT NOT NULL,
  created_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS templates(
  id INTEGER PRIMARY KEY,
  form_id INTEGER NOT NULL UNIQUE REFERENCES forms(id) ON DELETE CASCADE,
  subject TEXT NOT NULL,
  body_text TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS rules(
  id INTEGER PRIMARY KEY,
  form_id INTEGER NOT NULL REFERENCES forms(id) ON DELETE CASCADE,
  position INTEGER NOT NULL,
  question_id TEXT NOT NULL,
  op TEXT NOT NULL,
  value TEXT NOT NULL,
  subject TEXT NOT NULL,
  body_text TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS responses(
  id INTEGER PRIMARY KEY,
  form_id INTEGER NOT NULL REFERENCES forms(id) ON DELETE CASCADE,
  google_response_id TEXT NOT NULL,
  answers_json TEXT NOT NULL,
  submitted_at TEXT NOT NULL,
  received_at INTEGER NOT NULL,
  UNIQUE(form_id, google_response_id));
CREATE TABLE IF NOT EXISTS sends(
  id INTEGER PRIMARY KEY,
  response_id INTEGER NOT NULL UNIQUE REFERENCES responses(id) ON DELETE CASCADE,
  to_addr TEXT NOT NULL DEFAULT '',
  subject TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL,
  attempts INTEGER NOT NULL DEFAULT 0,
  next_attempt_at INTEGER NOT NULL DEFAULT 0,
  error TEXT NOT NULL DEFAULT '',
  gmail_msg_id TEXT NOT NULL DEFAULT '',
  eml_path TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS sends_status_idx ON sends(status, next_attempt_at);
`

// Open opens (and creates) the database at path.
func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// One connection keeps PRAGMAs in effect and avoids SQLITE_BUSY between goroutines.
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		`PRAGMA busy_timeout=5000`,
		`PRAGMA journal_mode=WAL`,
		`PRAGMA foreign_keys=ON`,
	} {
		if _, err := db.Exec(q); err != nil {
			db.Close()
			return nil, err
		}
	}
	if _, err := db.Exec(schema + healthSchema + pluginSchema + pdfModeSchema + pdfDocSchema + pdfTemplateSchema + emailTemplateSchema + pptxSchema + slidesSchema); err != nil {
		db.Close()
		return nil, err
	}
	for _, col := range []string{"to_override", "to_original"} {
		if err := addColumn(db, "sends", col, "TEXT NOT NULL DEFAULT ''"); err != nil {
			db.Close()
			return nil, err
		}
	}
	return &Store{db: db}, nil
}

// addColumn adds a column to a table made by an earlier version of the app, if it is not there yet.
func addColumn(db *sql.DB, table, col, ddl string) error {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return err
	}
	have := false
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		have = have || n == col
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if have {
		return nil
	}
	_, err = db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + col + ` ` + ddl)
	return err
}

func (s *Store) Close() error { return s.db.Close() }

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---- settings and account ----

func (s *Store) Setting(k string) string {
	var v string
	if err := s.db.QueryRow(`SELECT v FROM settings WHERE k=?`, k).Scan(&v); err != nil {
		return ""
	}
	return v
}

func (s *Store) SetSetting(k, v string) error {
	_, err := s.db.Exec(`INSERT INTO settings(k,v) VALUES(?,?) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, k, v)
	return err
}

func (s *Store) Account() string           { return s.Setting("account_email") }
func (s *Store) SetAccount(e string) error { return s.SetSetting("account_email", e) }
func (s *Store) ClearAccount() error {
	_, err := s.db.Exec(`DELETE FROM settings WHERE k='account_email'`)
	return err
}

// ---- forms ----

const formCols = `f.id,f.google_form_id,f.title,f.recipient_question_id,f.checkpoint,f.paused,f.questions_json,t.subject,t.body_text`

type scanner interface{ Scan(dest ...any) error }

func scanForm(sc scanner) (*Form, error) {
	var f Form
	var paused int
	var qj string
	if err := sc.Scan(&f.ID, &f.GoogleID, &f.Title, &f.RecipientQ, &f.Checkpoint, &paused, &qj, &f.Subject, &f.Body); err != nil {
		return nil, err
	}
	f.Paused = paused != 0
	if err := json.Unmarshal([]byte(qj), &f.Questions); err != nil {
		return nil, err
	}
	return &f, nil
}

// AddForm stores a form and its template. f.Checkpoint should be "now" so old responses are never emailed.
func (s *Store) AddForm(f *Form) error {
	qj, err := json.Marshal(f.Questions)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO forms(google_form_id,title,recipient_question_id,checkpoint,paused,questions_json,created_at) VALUES(?,?,?,?,?,?,?)`,
		f.GoogleID, f.Title, f.RecipientQ, f.Checkpoint, b2i(f.Paused), string(qj), time.Now().Unix())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return ErrDuplicate
		}
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO templates(form_id,subject,body_text) VALUES(?,?,?)`, id, f.Subject, f.Body); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	f.ID = id
	return nil
}

func (s *Store) Forms() ([]Form, error) {
	rows, err := s.db.Query(`SELECT ` + formCols + ` FROM forms f JOIN templates t ON t.form_id=f.id ORDER BY f.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Form
	for rows.Next() {
		f, err := scanForm(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *f)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		if out[i].Rules, err = s.Rules(out[i].ID); err != nil {
			return nil, err
		}
		if out[i].PDF, err = s.PDFSettings(out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Rules returns a form's rules in the order they run (never nil, so it encodes as []).
func (s *Store) Rules(formID int64) ([]Rule, error) {
	rows, err := s.db.Query(`SELECT id,question_id,op,value,subject,body_text FROM rules WHERE form_id=? ORDER BY position`, formID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		var r Rule
		if err := rows.Scan(&r.ID, &r.QuestionID, &r.Op, &r.Value, &r.Subject, &r.Body); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetRules replaces all of a form's rules at once, keeping the given order.
func (s *Store) SetRules(formID int64, rules []Rule) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var one int
	if err := tx.QueryRow(`SELECT 1 FROM forms WHERE id=?`, formID).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if _, err := tx.Exec(`DELETE FROM rules WHERE form_id=?`, formID); err != nil {
		return err
	}
	for i, r := range rules {
		if _, err := tx.Exec(`INSERT INTO rules(form_id,position,question_id,op,value,subject,body_text) VALUES(?,?,?,?,?,?,?)`,
			formID, i, r.QuestionID, r.Op, r.Value, r.Subject, r.Body); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Form(id int64) (*Form, error) {
	f, err := scanForm(s.db.QueryRow(`SELECT `+formCols+` FROM forms f JOIN templates t ON t.form_id=f.id WHERE f.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if f.Rules, err = s.Rules(f.ID); err != nil {
		return nil, err
	}
	f.PDF, err = s.PDFSettings(f.ID)
	return f, err
}

func (s *Store) UpdateForm(id int64, recipientQ string, paused bool, subject, body string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE forms SET recipient_question_id=?, paused=? WHERE id=?`, recipientQ, b2i(paused), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.Exec(`UPDATE templates SET subject=?, body_text=? WHERE form_id=?`, subject, body, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) DeleteForm(id int64) error {
	res, err := s.db.Exec(`DELETE FROM forms WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- responses and the send queue ----

// IngestResponses saves new responses and queues one send per new response, then moves the checkpoint,
// all in one transaction. Responses already stored are ignored (UNIQUE form_id + response id).
func (s *Store) IngestResponses(formID int64, rs []Incoming, checkpoint string) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	n := 0
	for _, r := range rs {
		aj, err := json.Marshal(r.Answers)
		if err != nil {
			return 0, err
		}
		res, err := tx.Exec(`INSERT INTO responses(form_id,google_response_id,answers_json,submitted_at,received_at) VALUES(?,?,?,?,?)
			ON CONFLICT(form_id,google_response_id) DO NOTHING`, formID, r.ID, string(aj), r.SubmittedRaw, now)
		if err != nil {
			return 0, err
		}
		if aff, _ := res.RowsAffected(); aff == 0 {
			continue
		}
		rid, err := res.LastInsertId()
		if err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`INSERT INTO sends(response_id,status,created_at,updated_at) VALUES(?,'pending',?,?)`, rid, now, now); err != nil {
			return 0, err
		}
		n++
	}
	if checkpoint != "" {
		if _, err := tx.Exec(`UPDATE forms SET checkpoint=? WHERE id=?`, checkpoint, formID); err != nil {
			return 0, err
		}
	}
	return n, tx.Commit()
}

// ClaimNext atomically moves one due pending send to "sending" and returns its id.
func (s *Store) ClaimNext(now int64) (int64, bool, error) {
	var id int64
	err := s.db.QueryRow(`UPDATE sends SET status='sending', attempts=attempts+1, updated_at=?
		WHERE id=(SELECT id FROM sends WHERE status='pending' AND next_attempt_at<=? ORDER BY id LIMIT 1)
		RETURNING id`, now, now).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return id, true, nil
}

func (s *Store) LoadJob(sendID int64) (*Job, error) {
	var j Job
	var qj, aj string
	err := s.db.QueryRow(`SELECT s.id, s.attempts, f.id, f.title, f.recipient_question_id, f.questions_json, t.subject, t.body_text, r.answers_json, s.to_override
		FROM sends s JOIN responses r ON r.id=s.response_id JOIN forms f ON f.id=r.form_id JOIN templates t ON t.form_id=f.id
		WHERE s.id=?`, sendID).Scan(&j.SendID, &j.Attempts, &j.FormID, &j.FormTitle, &j.RecipientQ, &qj, &j.Subject, &j.Body, &aj, &j.ToOverride)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(qj), &j.Questions); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(aj), &j.Answers); err != nil {
		return nil, err
	}
	if j.Answers == nil {
		j.Answers = map[string]string{}
	}
	if j.Rules, err = s.Rules(j.FormID); err != nil {
		return nil, err
	}
	if j.PDF, err = s.PDFSettingsFull(j.FormID); err != nil {
		return nil, err
	}
	return &j, nil
}

func (s *Store) MarkSent(id int64, gmailID, emlPath, to, subject string) error {
	_, err := s.db.Exec(`UPDATE sends SET status='sent', error='', gmail_msg_id=?, eml_path=?, to_addr=?, subject=?, updated_at=? WHERE id=?`,
		gmailID, emlPath, to, subject, time.Now().Unix(), id)
	return err
}

func (s *Store) MarkFailed(id int64, msg, to, subject string) error {
	_, err := s.db.Exec(`UPDATE sends SET status='failed', error=?, to_addr=?, subject=?, updated_at=? WHERE id=?`,
		msg, to, subject, time.Now().Unix(), id)
	return err
}

func (s *Store) MarkSkipped(id int64, reason, to string) error {
	_, err := s.db.Exec(`UPDATE sends SET status='skipped', error=?, to_addr=?, updated_at=? WHERE id=?`,
		reason, to, time.Now().Unix(), id)
	return err
}

// Requeue puts a send back to pending. refund=true gives back the attempt that was just counted
// (used when the failure was not the email's fault: daily limit, sign-in expired).
func (s *Store) Requeue(id int64, next int64, msg string, refund bool) error {
	_, err := s.db.Exec(`UPDATE sends SET status='pending', next_attempt_at=?, error=?,
		attempts=CASE WHEN ? THEN MAX(attempts-1,0) ELSE attempts END, updated_at=? WHERE id=?`,
		next, msg, b2i(refund), time.Now().Unix(), id)
	return err
}

// Resend queues a failed send again. Returns false if the send is not in the failed state.
func (s *Store) Resend(id int64) (bool, error) {
	res, err := s.db.Exec(`UPDATE sends SET status='pending', attempts=0, next_attempt_at=0, error='', updated_at=? WHERE id=? AND status='failed'`,
		time.Now().Unix(), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// RecoverInterrupted marks sends left in "sending" by a crash as failed. It never retries them on its
// own because Gmail may already have accepted the message.
// ResendTo gives a failed or skipped email a corrected address and queues it again. The answer the person
// gave is left as it was; only this one send uses the new address. It returns false when the send is not
// failed or skipped (an email that already went out is never sent a second time).
func (s *Store) ResendTo(id int64, addr string) (bool, error) {
	res, err := s.db.Exec(`UPDATE sends SET status='pending', attempts=0, next_attempt_at=0, error='',
		to_original=CASE WHEN to_override='' THEN to_addr ELSE to_original END, to_override=?, to_addr=?, updated_at=?
		WHERE id=? AND status IN ('failed','skipped')`, addr, addr, time.Now().Unix(), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Store) RecoverInterrupted() (int64, error) {
	res, err := s.db.Exec(`UPDATE sends SET status='failed',
		error='The app closed while sending. It may or may not have gone out: check your Gmail Sent folder, then press Resend if it is missing.',
		updated_at=? WHERE status='sending'`, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) ListSends(status string, limit int) ([]SendRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT s.id, f.title, s.to_addr, s.subject, s.status, s.error, s.attempts, s.updated_at,
		CASE WHEN s.to_override<>'' THEN s.to_original ELSE '' END
		FROM sends s JOIN responses r ON r.id=s.response_id JOIN forms f ON f.id=r.form_id
		WHERE (?='' OR s.status=?) ORDER BY s.id DESC LIMIT ?`, status, status, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SendRow{}
	for rows.Next() {
		var r SendRow
		if err := rows.Scan(&r.ID, &r.Form, &r.To, &r.Subject, &r.Status, &r.Error, &r.Attempts, &r.UpdatedAt, &r.FixedFrom); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) SentSince(ts int64) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM sends WHERE status='sent' AND updated_at>=?`, ts).Scan(&n)
	return n, err
}
