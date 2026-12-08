package store

import (
	"database/sql"
	"errors"
)

const pdfSchema = `
CREATE TABLE IF NOT EXISTS form_pdf(
  form_id INTEGER PRIMARY KEY REFERENCES forms(id) ON DELETE CASCADE,
  slides_id TEXT NOT NULL,
  filename TEXT NOT NULL,
  enabled INTEGER NOT NULL DEFAULT 0);
`

// FormPDF says whether a form's replies carry a PDF made from a Google Slides template.
type FormPDF struct {
	SlidesID string `json:"slidesId"`
	Filename string `json:"filename"` // may contain {{answers}}; ".pdf" is added if missing
	Enabled  bool   `json:"enabled"`
}

// PDF returns a form's PDF setting; a form with none returns the zero value (off).
func (s *Store) PDF(formID int64) (FormPDF, error) {
	var p FormPDF
	var en int
	err := s.db.QueryRow(`SELECT slides_id,filename,enabled FROM form_pdf WHERE form_id=?`, formID).Scan(&p.SlidesID, &p.Filename, &en)
	if errors.Is(err, sql.ErrNoRows) {
		return FormPDF{}, nil
	}
	p.Enabled = en != 0
	return p, err
}

func (s *Store) SetPDF(formID int64, p FormPDF) error {
	var one int
	if err := s.db.QueryRow(`SELECT 1 FROM forms WHERE id=?`, formID).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	_, err := s.db.Exec(`INSERT INTO form_pdf(form_id,slides_id,filename,enabled) VALUES(?,?,?,?)
		ON CONFLICT(form_id) DO UPDATE SET slides_id=excluded.slides_id, filename=excluded.filename, enabled=excluded.enabled`,
		formID, p.SlidesID, p.Filename, b2i(p.Enabled))
	return err
}
