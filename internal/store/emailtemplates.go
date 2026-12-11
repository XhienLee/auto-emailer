package store

import (
	"time"
)

const emailTemplateSchema = `
CREATE TABLE IF NOT EXISTS email_templates(
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE,
  subject TEXT NOT NULL, body TEXT NOT NULL,
  updated_at INTEGER NOT NULL);
`

// EmailTemplate is a saved subject and message that can be copied into any form's reply.
// Applying one copies the text, so later edits to a template never change a form that already used it.
type EmailTemplate struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Subject   string `json:"subject"`
	Body      string `json:"body"`
	UpdatedAt int64  `json:"updatedAt"`
}

func (s *Store) EmailTemplates() ([]EmailTemplate, error) {
	rows, err := s.db.Query(`SELECT id,name,subject,body,updated_at FROM email_templates ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EmailTemplate{}
	for rows.Next() {
		var t EmailTemplate
		if err := rows.Scan(&t.ID, &t.Name, &t.Subject, &t.Body, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) CreateEmailTemplate(name, subject, body string) (EmailTemplate, error) {
	now := time.Now().Unix()
	res, err := s.db.Exec(`INSERT INTO email_templates(name,subject,body,updated_at) VALUES(?,?,?,?)`, name, subject, body, now)
	if isUnique(err) {
		return EmailTemplate{}, ErrDuplicate
	}
	if err != nil {
		return EmailTemplate{}, err
	}
	id, _ := res.LastInsertId()
	return EmailTemplate{ID: id, Name: name, Subject: subject, Body: body, UpdatedAt: now}, nil
}

func (s *Store) UpdateEmailTemplate(id int64, name, subject, body string) (EmailTemplate, error) {
	now := time.Now().Unix()
	res, err := s.db.Exec(`UPDATE email_templates SET name=?,subject=?,body=?,updated_at=? WHERE id=?`, name, subject, body, now, id)
	if isUnique(err) {
		return EmailTemplate{}, ErrDuplicate
	}
	if err != nil {
		return EmailTemplate{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return EmailTemplate{}, ErrNotFound
	}
	return EmailTemplate{ID: id, Name: name, Subject: subject, Body: body, UpdatedAt: now}, nil
}

func (s *Store) DeleteEmailTemplate(id int64) error {
	res, err := s.db.Exec(`DELETE FROM email_templates WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
