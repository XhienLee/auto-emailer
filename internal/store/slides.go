package store

import (
	"database/sql"
	"errors"
)

const slidesSchema = `
CREATE TABLE IF NOT EXISTS form_slides(
  form_id INTEGER PRIMARY KEY REFERENCES forms(id) ON DELETE CASCADE,
  slides_id TEXT NOT NULL DEFAULT '',
  filename TEXT NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  own INTEGER NOT NULL DEFAULT 0);
`

// PDFSlides makes the PDF from a Google Slides template: copy it, fill in the copy, export it, delete the copy.
const PDFSlides = "slides"

// SlidesPDF is the Google Slides template a form's PDF is made from.
type SlidesPDF struct {
	SlidesID    string `json:"slidesId"`
	Filename    string `json:"filename"` // may contain {{answers}}; ".pdf" is added if missing
	Name        string `json:"name"`     // the deck's title in Google Drive, for display
	Own         bool   `json:"own"`      // made by this app (so the narrow Drive permission can reach it)
	HasTemplate bool   `json:"hasTemplate"`
}

func defaultSlides() SlidesPDF { return SlidesPDF{Filename: "Your document"} }

func (s *Store) Slides(formID int64) (SlidesPDF, error) {
	d := defaultSlides()
	var own int
	err := s.db.QueryRow(`SELECT slides_id,filename,name,own FROM form_slides WHERE form_id=?`, formID).Scan(&d.SlidesID, &d.Filename, &d.Name, &own)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultSlides(), nil
	}
	d.Own, d.HasTemplate = own != 0, d.SlidesID != ""
	return d, err
}

// SetSlidesFilename saves only the PDF file name.
func (s *Store) SetSlidesFilename(formID int64, filename string) error {
	if err := s.requireForm(formID); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO form_slides(form_id,filename) VALUES(?,?) ON CONFLICT(form_id) DO UPDATE SET filename=excluded.filename`, formID, filename)
	return err
}

// SetSlidesTemplate points a form at a deck (made by this app when own is true).
func (s *Store) SetSlidesTemplate(formID int64, id, name string, own bool) error {
	if err := s.requireForm(formID); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO form_slides(form_id,slides_id,filename,name,own) VALUES(?,?,'Your document',?,?)
		ON CONFLICT(form_id) DO UPDATE SET slides_id=excluded.slides_id, name=excluded.name, own=excluded.own`, formID, id, name, b2i(own))
	return err
}

// ClearSlidesTemplate forgets the deck (it is never deleted from Drive) and switches the PDF off if it used it.
func (s *Store) ClearSlidesTemplate(formID int64) error {
	if err := s.requireForm(formID); err != nil {
		return err
	}
	if _, err := s.db.Exec(`UPDATE form_slides SET slides_id='', name='', own=0 WHERE form_id=?`, formID); err != nil {
		return err
	}
	_, err := s.db.Exec(`UPDATE form_pdfmode SET mode='off' WHERE form_id=? AND mode='slides'`, formID)
	return err
}

func (s *Store) requireForm(formID int64) error {
	var one int
	if err := s.db.QueryRow(`SELECT 1 FROM forms WHERE id=?`, formID).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	return nil
}
