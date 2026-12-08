package engine

import (
	"context"
	"net/http"
	"strings"
	"unicode"

	"autoemailer/internal/google"
	"autoemailer/internal/store"
)

const maxPDFValue = 2000

// pdfValue makes an answer safe to put on a slide: no control characters, bounded length.
func pdfValue(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || isBidi(r) {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > maxPDFValue {
		s = string(r[:maxPDFValue]) + "…"
	}
	return s
}

// PDFReplacements maps each {{Question}} placeholder to the person's answer (empty if unanswered).
func PDFReplacements(qs []store.Question, answers map[string]string) map[string]string {
	m := make(map[string]string, len(qs))
	for _, q := range qs {
		m["{{"+q.Title+"}}"] = pdfValue(answers[q.ID])
	}
	return m
}

// PDFName builds the attachment name from the template, with answers filled in and unsafe characters removed.
func PDFName(tpl string, qs []store.Question, answers map[string]string) string {
	byTitle := map[string]string{}
	for _, q := range qs {
		byTitle[strings.ToLower(strings.TrimSpace(q.Title))] = q.ID
	}
	name := Render(tpl, func(s string) string { return s }, func(s string) string { return s }, func(t string) string {
		return answers[byTitle[strings.ToLower(strings.TrimSpace(t))]]
	})
	name = SafeFileName(name)
	if !strings.HasSuffix(strings.ToLower(name), ".pdf") {
		name += ".pdf"
	}
	return name
}

// MakePDFAttachment fills the form's Slides template with one person's answers and returns the PDF.
func MakePDFAttachment(ctx context.Context, hc *http.Client, cfg store.FormPDF, qs []store.Question, answers map[string]string) (Attachment, error) {
	data, err := google.MakePDF(ctx, hc, cfg.SlidesID, PDFReplacements(qs, answers))
	if err != nil {
		return Attachment{}, err
	}
	return Attachment{Name: PDFName(cfg.Filename, qs, answers), Type: "application/pdf", Data: data}, nil
}
