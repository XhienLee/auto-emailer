package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"
)

const pdfTemplateSchema = `
CREATE TABLE IF NOT EXISTS pdf_templates(
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE,
  filename TEXT NOT NULL, title TEXT NOT NULL, body TEXT NOT NULL, footer TEXT NOT NULL,
  color TEXT NOT NULL, logo BLOB, logo_mime TEXT NOT NULL DEFAULT '',
  updated_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS form_pdftemplate(
  form_id INTEGER PRIMARY KEY REFERENCES forms(id) ON DELETE CASCADE,
  template_id INTEGER NOT NULL REFERENCES pdf_templates(id));
`

// PDFTemplate is a saved PDF design that any form can use. It is separate from a form's own design,
// a PowerPoint file and Google Slides.
type PDFTemplate struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	PDFDoc           // filename, title, body, footer, colour, logo
	Uses      int    `json:"uses"` // how many forms use it
	UpdatedAt int64  `json:"updatedAt"`
}

// ErrInUse is returned when a template cannot be deleted because forms still use it.
var ErrInUse = errors.New("in use")

func (s *Store) PDFTemplates() ([]PDFTemplate, error) {
	rows, err := s.db.Query(`SELECT t.id,t.name,t.filename,t.title,t.body,t.footer,t.color,length(t.logo),t.updated_at,
		(SELECT count(*) FROM form_pdftemplate f JOIN form_pdfmode m ON m.form_id=f.form_id AND m.mode='template' WHERE f.template_id=t.id) FROM pdf_templates t ORDER BY t.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PDFTemplate{}
	for rows.Next() {
		var t PDFTemplate
		var logoLen sql.NullInt64
		if err := rows.Scan(&t.ID, &t.Name, &t.Filename, &t.Title, &t.Body, &t.Footer, &t.Color, &logoLen, &t.UpdatedAt, &t.Uses); err != nil {
			return nil, err
		}
		t.HasLogo = logoLen.Valid && logoLen.Int64 > 0
		out = append(out, t)
	}
	return out, rows.Err()
}

// PDFTemplate returns one template, with its logo.
func (s *Store) PDFTemplate(id int64) (PDFTemplate, error) {
	var t PDFTemplate
	err := s.db.QueryRow(`SELECT id,name,filename,title,body,footer,color,logo,logo_mime,updated_at,
		(SELECT count(*) FROM form_pdftemplate f JOIN form_pdfmode m ON m.form_id=f.form_id AND m.mode='template' WHERE f.template_id=pdf_templates.id) FROM pdf_templates WHERE id=?`, id).
		Scan(&t.ID, &t.Name, &t.Filename, &t.Title, &t.Body, &t.Footer, &t.Color, &t.Logo, &t.LogoMime, &t.UpdatedAt, &t.Uses)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	t.HasLogo = len(t.Logo) > 0
	return t, err
}

func isUnique(err error) bool { return err != nil && strings.Contains(err.Error(), "UNIQUE") }

func (s *Store) CreatePDFTemplate(name string, d PDFDoc) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO pdf_templates(name,filename,title,body,footer,color,logo,logo_mime,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`,
		name, d.Filename, d.Title, d.Body, d.Footer, d.Color, d.Logo, d.LogoMime, time.Now().Unix())
	if isUnique(err) {
		return 0, ErrDuplicate
	}
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdatePDFTemplate saves changes. A nil Logo keeps the stored logo; removeLogo clears it.
func (s *Store) UpdatePDFTemplate(id int64, name string, d PDFDoc, removeLogo bool) error {
	cur, err := s.PDFTemplate(id)
	if err != nil {
		return err
	}
	logo, mime := cur.Logo, cur.LogoMime
	if removeLogo {
		logo, mime = nil, ""
	}
	if d.Logo != nil {
		logo, mime = d.Logo, d.LogoMime
	}
	_, err = s.db.Exec(`UPDATE pdf_templates SET name=?,filename=?,title=?,body=?,footer=?,color=?,logo=?,logo_mime=?,updated_at=? WHERE id=?`,
		name, d.Filename, d.Title, d.Body, d.Footer, d.Color, logo, mime, time.Now().Unix(), id)
	if isUnique(err) {
		return ErrDuplicate
	}
	return err
}

// DeletePDFTemplate removes a template that no form uses.
func (s *Store) DeletePDFTemplate(id int64) error {
	var uses int
	if err := s.db.QueryRow(`SELECT count(*) FROM form_pdftemplate f JOIN form_pdfmode m ON m.form_id=f.form_id AND m.mode='template' WHERE f.template_id=?`, id).Scan(&uses); err != nil {
		return err
	}
	if uses > 0 {
		return ErrInUse
	}
	// Forms that picked it earlier but moved to another PDF option only keep a stale link.
	if _, err := s.db.Exec(`DELETE FROM form_pdftemplate WHERE template_id=?`, id); err != nil {
		return err
	}
	res, err := s.db.Exec(`DELETE FROM pdf_templates WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// FormsUsingTemplate lists the forms whose PDF is currently made from a template.
func (s *Store) FormsUsingTemplate(id int64) ([]int64, error) {
	rows, err := s.db.Query(`SELECT f.form_id FROM form_pdftemplate f JOIN form_pdfmode m ON m.form_id=f.form_id AND m.mode='template' WHERE f.template_id=?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var f int64
		if err := rows.Scan(&f); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// SetFormTemplate chooses the template a form's PDF is made from.
func (s *Store) SetFormTemplate(formID, templateID int64) error {
	if _, err := s.PDFTemplate(templateID); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO form_pdftemplate(form_id,template_id) VALUES(?,?) ON CONFLICT(form_id) DO UPDATE SET template_id=excluded.template_id`, formID, templateID)
	return err
}

// FormTemplateID is the template chosen for a form, or 0.
func (s *Store) FormTemplateID(formID int64) (int64, error) {
	var id int64
	err := s.db.QueryRow(`SELECT template_id FROM form_pdftemplate WHERE form_id=?`, formID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}
