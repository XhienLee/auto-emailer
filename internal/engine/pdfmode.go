package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"autoemailer/internal/store"
)

// PDFDeps are the things making a PDF may need from the rest of the app.
type PDFDeps struct {
	DataDir string                       // where a downloaded LibreOffice lives
	Client  func() (*http.Client, error) // the signed-in Google client; used by the Slides option
}

func (w *Worker) pdfDeps() PDFDeps {
	d := PDFDeps{DataDir: w.DataDir}
	if w.Sess != nil {
		d.Client = w.Sess.Client
	}
	return d
}

// MakeFormPDF makes one person's PDF the way the form is set up: designed in the app, filled in from a
// PowerPoint file, or (in the other file) copied from a Google Slides template.
func MakeFormPDF(ctx context.Context, deps PDFDeps, p store.PDFSettings, qs []store.Question, answers map[string]string) (Attachment, error) {
	switch p.Mode {
	case store.PDFDesign:
		return MakeBrowserPDF(ctx, p.Design, qs, answers)
	case store.PDFPPTX:
		return MakePPTXPDF(ctx, deps.DataDir, p.PPTX, qs, answers)
	}
	return Attachment{}, errors.New("this form has no PDF set up")
}

// PDFName builds the attachment name from the template, with answers filled in and unsafe characters removed.
func PDFName(tpl string, qs []store.Question, answers map[string]string) string {
	id := func(s string) string { return s }
	name := SafeFileName(Render(tpl, id, id, lookupBy(qs, answers)))
	if name == "" || name == "attachment.txt" {
		name = "document"
	}
	if !strings.HasSuffix(strings.ToLower(name), ".pdf") {
		name += ".pdf"
	}
	return name
}

// FriendlyPDF explains a failure of the PDF step in one plain sentence.
func FriendlyPDF(err error) string {
	switch {
	case errors.Is(err, ErrNoBrowser):
		return "Making the PDF needs Google Chrome or Microsoft Edge on this computer. Install one, then press Resend."
	case errors.Is(err, ErrNoOffice):
		return "Making the PDF needs LibreOffice (free) on this computer. Install it, then press Resend."
	case errors.Is(err, context.DeadlineExceeded):
		return "Making the PDF took too long. Trying again later."
	}
	return "Could not make the PDF: " + err.Error()
}

// pdfFailed handles a failure while making the PDF. An email that should carry a PDF is never sent without it.
func (w *Worker) pdfFailed(job *store.Job, err error, p Prepared, now time.Time) {
	msg := FriendlyPDF(err)
	missing := errors.Is(err, ErrNoBrowser) || errors.Is(err, ErrNoOffice) // retrying cannot help until the person installs it
	if missing || job.Attempts >= MaxAttempts {
		if !missing && job.Attempts >= MaxAttempts {
			msg = fmt.Sprintf("Gave up after %d tries. %s", job.Attempts, msg)
		}
		_ = w.Store.MarkFailed(job.SendID, msg, p.To, p.Subject)
	} else {
		_ = w.Store.Requeue(job.SendID, now.Add(Backoff(job.Attempts)).Unix(), msg, false)
	}
	w.Log.Warn("pdf failed", "send", job.SendID, "err", err)
}
