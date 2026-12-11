package store

import (
	"database/sql"
	"errors"
)

const pdfModeSchema = `
CREATE TABLE IF NOT EXISTS form_pdfmode(
  form_id INTEGER PRIMARY KEY REFERENCES forms(id) ON DELETE CASCADE,
  mode TEXT NOT NULL);
`

// How a form's PDF attachment is made. Exactly one is active per form.
const (
	PDFOff    = "off"
	PDFDesign = "design" // a page designed in the app, printed by Chrome or Edge
	PDFPPTX   = "pptx"   // an uploaded PowerPoint file, converted by LibreOffice
	// PDFTemplate uses a saved template from the Templates page.
	PDFTemplateMode = "template"
)

// PDFSettings is everything about a form's PDF attachment. Each option keeps its own details, so switching
// between them never loses what was set up.
type PDFSettings struct {
	Mode   string    `json:"mode"`
	Design PDFDoc    `json:"design"`
	PPTX   PPTXDoc   `json:"pptx"`
	Slides SlidesPDF `json:"slides"`
	// TemplateID and TemplateName are the saved template this form uses, if any.
	TemplateID   int64  `json:"templateId"`
	TemplateName string `json:"templateName"`
	// TemplateDoc is the template's design with its logo. Only filled by PDFSettingsFull.
	TemplateDoc PDFDoc `json:"-"`
}

func ValidPDFMode(m string) bool {
	return m == PDFOff || m == PDFDesign || m == PDFPPTX || m == PDFSlides || m == PDFTemplateMode
}

func (s *Store) PDFMode(formID int64) (string, error) {
	var m string
	err := s.db.QueryRow(`SELECT mode FROM form_pdfmode WHERE form_id=?`, formID).Scan(&m)
	if errors.Is(err, sql.ErrNoRows) || !ValidPDFMode(m) {
		return PDFOff, nil
	}
	return m, err
}

// SetPDFMode chooses how (or whether) a form's replies carry a PDF.
func (s *Store) SetPDFMode(formID int64, mode string) error {
	if !ValidPDFMode(mode) {
		return errors.New("unknown PDF mode")
	}
	var one int
	if err := s.db.QueryRow(`SELECT 1 FROM forms WHERE id=?`, formID).Scan(&one); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	_, err := s.db.Exec(`INSERT INTO form_pdfmode(form_id,mode) VALUES(?,?) ON CONFLICT(form_id) DO UPDATE SET mode=excluded.mode`, formID, mode)
	return err
}

// PDFSettings returns the mode and each option's settings, without the uploaded files (so listing forms stays light).
func (s *Store) PDFSettings(formID int64) (PDFSettings, error) {
	var p PDFSettings
	var err error
	if p.Mode, err = s.PDFMode(formID); err != nil {
		return p, err
	}
	if p.Design, err = s.PDFDoc(formID); err != nil {
		return p, err
	}
	if p.PPTX, err = s.PPTX(formID); err != nil {
		return p, err
	}
	if p.Slides, err = s.Slides(formID); err != nil {
		return p, err
	}
	if p.TemplateID, err = s.FormTemplateID(formID); err != nil {
		return p, err
	}
	if p.TemplateID != 0 {
		var name string
		if err := s.db.QueryRow(`SELECT name FROM pdf_templates WHERE id=?`, p.TemplateID).Scan(&name); err == nil {
			p.TemplateName = name
		}
	}
	return p, nil
}

// PDFSettingsFull is PDFSettings with the logo and the PowerPoint file, for making a PDF.
func (s *Store) PDFSettingsFull(formID int64) (PDFSettings, error) {
	p, err := s.PDFSettings(formID)
	if err != nil {
		return p, err
	}
	if p.PPTX, err = s.PPTXFile(formID); err != nil {
		return p, err
	}
	if p.TemplateID != 0 {
		t, err := s.PDFTemplate(p.TemplateID)
		if err != nil {
			return p, err
		}
		p.TemplateDoc = t.PDFDoc
	}
	return p, nil
}
