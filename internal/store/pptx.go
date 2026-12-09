package store

import (
	"database/sql"
	"encoding/json"
	"errors"
)

const pptxSchema = `
CREATE TABLE IF NOT EXISTS form_pptx(
  form_id INTEGER PRIMARY KEY REFERENCES forms(id) ON DELETE CASCADE,
  enabled INTEGER NOT NULL DEFAULT 0,
  filename TEXT NOT NULL,
  template_name TEXT NOT NULL DEFAULT '',
  placeholders TEXT NOT NULL DEFAULT '[]',
  template BLOB);
`

// PPTXDoc is the PowerPoint file a form's replies are made from. Each reply carries it, filled in, as a PDF.
type PPTXDoc struct {
	Enabled      bool     `json:"enabled"`
	Filename     string   `json:"filename"`
	TemplateName string   `json:"templateName"`
	HasTemplate  bool     `json:"hasTemplate"`
	Placeholders []string `json:"placeholders"`
	Template     []byte   `json:"-"`
}

func defaultPPTX() PPTXDoc { return PPTXDoc{Filename: "Your document", Placeholders: []string{}} }

// PPTX returns the settings without the file itself, so listing forms stays light.
func (s *Store) PPTX(formID int64) (PPTXDoc, error) {
	d := defaultPPTX()
	var en, n int
	var ph string
	err := s.db.QueryRow(`SELECT enabled,filename,template_name,placeholders,COALESCE(length(template),0) FROM form_pptx WHERE form_id=?`, formID).
		Scan(&en, &d.Filename, &d.TemplateName, &ph, &n)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultPPTX(), nil
	}
	if err != nil {
		return d, err
	}
	d.Enabled, d.HasTemplate = en != 0, n > 0
	if json.Unmarshal([]byte(ph), &d.Placeholders) != nil || d.Placeholders == nil {
		d.Placeholders = []string{}
	}
	return d, nil
}

// PPTXFile returns the settings with the PowerPoint file.
func (s *Store) PPTXFile(formID int64) (PPTXDoc, error) {
	d, err := s.PPTX(formID)
	if err != nil || !d.HasTemplate {
		return d, err
	}
	err = s.db.QueryRow(`SELECT template FROM form_pptx WHERE form_id=?`, formID).Scan(&d.Template)
	return d, err
}

// SetPPTX saves the settings. A non-nil Template replaces the stored file; removeTemplate clears it
// (and turns the PDF off). Otherwise the stored file is left alone.
func (s *Store) SetPPTX(formID int64, d PPTXDoc, removeTemplate bool) error {
	var one int
	if err := s.db.QueryRow(`SELECT 1 FROM forms WHERE id=?`, formID).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO form_pptx(form_id,enabled,filename) VALUES(?,0,?)`, formID, d.Filename); err != nil {
		return err
	}
	switch {
	case removeTemplate:
		_, err := s.db.Exec(`UPDATE form_pptx SET enabled=0, filename=?, template=NULL, template_name='', placeholders='[]' WHERE form_id=?`, d.Filename, formID)
		return err
	case d.Template != nil:
		ph := d.Placeholders
		if ph == nil {
			ph = []string{}
		}
		pj, _ := json.Marshal(ph)
		_, err := s.db.Exec(`UPDATE form_pptx SET enabled=?, filename=?, template=?, template_name=?, placeholders=? WHERE form_id=?`,
			b2i(d.Enabled), d.Filename, d.Template, d.TemplateName, string(pj), formID)
		return err
	}
	_, err := s.db.Exec(`UPDATE form_pptx SET enabled=?, filename=? WHERE form_id=?`, b2i(d.Enabled), d.Filename, formID)
	return err
}
