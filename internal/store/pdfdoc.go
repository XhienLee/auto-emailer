package store

import (
	"database/sql"
	"errors"
)

const pdfDocSchema = `
CREATE TABLE IF NOT EXISTS form_pdfdoc(
  form_id INTEGER PRIMARY KEY REFERENCES forms(id) ON DELETE CASCADE,
  enabled INTEGER NOT NULL DEFAULT 0,
  filename TEXT NOT NULL, title TEXT NOT NULL, body TEXT NOT NULL, footer TEXT NOT NULL,
  color TEXT NOT NULL, logo BLOB, logo_mime TEXT NOT NULL DEFAULT '');
`

// PDFColors are the accent colours people can pick. Only these values ever reach the page.
var PDFColors = []string{"#4338CA", "#17703F", "#B3261E", "#8F5200", "#0E7490", "#16181F"}

// PDFDoc is the in-app template for the PDF attached to a form's replies.
type PDFDoc struct {
	Enabled  bool   `json:"enabled"`
	Filename string `json:"filename"`
	Title    string `json:"title"`
	Body     string `json:"body"`
	Footer   string `json:"footer"`
	Color    string `json:"color"`
	HasLogo  bool   `json:"hasLogo"`
	LogoMime string `json:"-"`
	Logo     []byte `json:"-"`
}

func defaultPDFDoc() PDFDoc {
	return PDFDoc{Filename: "Your document", Color: PDFColors[0]}
}

func (s *Store) PDFDoc(formID int64) (PDFDoc, error) {
	d := defaultPDFDoc()
	var en int
	err := s.db.QueryRow(`SELECT enabled,filename,title,body,footer,color,logo,logo_mime FROM form_pdfdoc WHERE form_id=?`, formID).
		Scan(&en, &d.Filename, &d.Title, &d.Body, &d.Footer, &d.Color, &d.Logo, &d.LogoMime)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultPDFDoc(), nil
	}
	d.Enabled = en != 0
	d.HasLogo = len(d.Logo) > 0
	return d, err
}

// SetPDFDoc saves the template. A nil Logo keeps the stored logo; removeLogo clears it.
func (s *Store) SetPDFDoc(formID int64, d PDFDoc, removeLogo bool) error {
	cur, err := s.PDFDoc(formID)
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
	var one int
	if err := s.db.QueryRow(`SELECT 1 FROM forms WHERE id=?`, formID).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	_, err = s.db.Exec(`INSERT INTO form_pdfdoc(form_id,enabled,filename,title,body,footer,color,logo,logo_mime) VALUES(?,?,?,?,?,?,?,?,?)
		ON CONFLICT(form_id) DO UPDATE SET enabled=excluded.enabled, filename=excluded.filename, title=excluded.title,
		body=excluded.body, footer=excluded.footer, color=excluded.color, logo=excluded.logo, logo_mime=excluded.logo_mime`,
		formID, b2i(d.Enabled), d.Filename, d.Title, d.Body, d.Footer, d.Color, logo, mime)
	return err
}
