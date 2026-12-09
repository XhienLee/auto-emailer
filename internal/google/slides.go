package google

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

// ScopeDriveFile lets the app work only with files it made itself (a starter template, or a PowerPoint the
// person imports). Google treats it as a low-risk permission, so no review of the app is needed for it.
const ScopeDriveFile = "https://www.googleapis.com/auth/drive.file"

// ScopeDrive is full Drive access. It is only asked for when someone wants to use a deck they already have by
// pasting its link, and it needs Google's review before the app can be shared with the public.
const ScopeDrive = "https://www.googleapis.com/auth/drive"

var (
	driveBase  = "https://www.googleapis.com/drive/v3"
	uploadBase = "https://www.googleapis.com/upload/drive/v3"
	slidesBase = "https://slides.googleapis.com/v1"
)

const (
	slidesMime   = "application/vnd.google-apps.presentation"
	pptxMime     = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
	MaxPDFBytes  = 15 << 20
	tempFileName = "Auto Emailer temporary copy (safe to delete)"
)

var slidesIDRe = regexp.MustCompile(`/presentation/d/([A-Za-z0-9_-]{20,})`)
var bareIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{20,}$`)

// ParseSlidesID accepts a Google Slides link (or just the id) and returns the presentation id.
func ParseSlidesID(link string) (string, error) {
	link = strings.TrimSpace(link)
	if m := slidesIDRe.FindStringSubmatch(link); m != nil {
		return m[1], nil
	}
	if bareIDRe.MatchString(link) {
		return link, nil
	}
	return "", errors.New("That does not look like a Google Slides link. Open the slides and copy the address from the browser. It contains /presentation/d/.")
}

// CheckTemplate confirms the signed-in account can open the file and that it is a Slides presentation.
func CheckTemplate(ctx context.Context, hc *http.Client, id string) (string, error) {
	var out struct {
		Name     string `json:"name"`
		MimeType string `json:"mimeType"`
	}
	u := withQuery(driveBase+"/files/"+url.PathEscape(id), url.Values{"fields": {"name,mimeType"}, "supportsAllDrives": {"true"}})
	if err := get(ctx, hc, u, &out); err != nil {
		return "", err
	}
	if out.MimeType != slidesMime {
		return "", errors.New("That file is not a Google Slides presentation.")
	}
	return out.Name, nil
}

// MakePDF fills a copy of the template and returns it as a PDF. Each key of repl is replaced by its value
// everywhere in the slides, ignoring capitals. The temporary copy is always deleted, even on failure.
func MakePDF(ctx context.Context, hc *http.Client, templateID string, repl map[string]string) ([]byte, error) {
	// 1. copy, so the original template is never changed
	var cp struct {
		ID string `json:"id"`
	}
	body, _ := json.Marshal(map[string]string{"name": tempFileName})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		withQuery(driveBase+"/files/"+url.PathEscape(templateID)+"/copy", url.Values{"supportsAllDrives": {"true"}, "fields": {"id"}}), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if err := doJSON(hc, req, &cp); err != nil {
		return nil, err
	}
	if cp.ID == "" {
		return nil, errors.New("Google made the copy but returned no id")
	}
	// Deleting uses its own short deadline so a cancelled send still cleans up after itself.
	defer func() {
		dctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if dreq, err := http.NewRequestWithContext(dctx, http.MethodDelete,
			withQuery(driveBase+"/files/"+url.PathEscape(cp.ID), url.Values{"supportsAllDrives": {"true"}}), nil); err == nil {
			_ = doJSON(hc, dreq, nil)
		}
	}()

	// 2. replace the placeholders in the copy (longest first, so {{Name}} cannot hit part of {{Name 2}})
	keys := make([]string, 0, len(repl))
	for k := range repl {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	var reqs []map[string]any
	for _, k := range keys {
		reqs = append(reqs, map[string]any{"replaceAllText": map[string]any{
			"containsText": map[string]any{"text": k, "matchCase": false},
			"replaceText":  repl[k],
		}})
	}
	if len(reqs) > 0 {
		b, _ := json.Marshal(map[string]any{"requests": reqs})
		ureq, err := http.NewRequestWithContext(ctx, http.MethodPost, slidesBase+"/presentations/"+url.PathEscape(cp.ID)+":batchUpdate", bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		ureq.Header.Set("Content-Type", "application/json")
		if err := doJSON(hc, ureq, nil); err != nil {
			return nil, err
		}
	}

	// 3. export the filled copy as a PDF
	ereq, err := http.NewRequestWithContext(ctx, http.MethodGet,
		withQuery(driveBase+"/files/"+url.PathEscape(cp.ID)+"/export", url.Values{"mimeType": {"application/pdf"}}), nil)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(ereq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxPDFBytes+1))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		return nil, &APIError{Status: resp.StatusCode, Body: trunc(string(data), 300), Kind: classify(resp.StatusCode, string(data))}
	}
	if len(data) > MaxPDFBytes {
		return nil, &APIError{Status: 413, Body: "the PDF is larger than 15 MB", Kind: Permanent}
	}
	if !bytes.HasPrefix(data, []byte("%PDF")) {
		return nil, &APIError{Status: 502, Body: "Google did not return a PDF", Kind: Temporary}
	}
	return data, nil
}

// FriendlyPDF explains a failure of the PDF steps in one plain sentence.
func FriendlyPDF(err error) string {
	var ae *APIError
	if errors.As(err, &ae) && !IsReauth(err) {
		switch {
		case ae.Status == 404:
			return "Google could not open your Slides template. It may have been deleted. Create or import it again."
		case ae.Status == 403 && ae.Kind == Permanent:
			return "Google did not allow this. Open Forms, then PDF attachment, and allow Google Drive access again."
		case ae.Status == 413:
			return "The PDF is larger than 15 MB, so it was not sent."
		}
	}
	return fmt.Sprintf("Could not make the PDF. %s", Friendly(err))
}

// SlidesURL is where a person edits a deck in Google Slides.
func SlidesURL(id string) string {
	return "https://docs.google.com/presentation/d/" + url.PathEscape(id) + "/edit"
}

// CreateTemplate makes a new Slides deck in the person's Drive with a little starter text, and returns its id.
// titleText and subtitleText are placed in the first slide's title and subtitle boxes when they exist.
func CreateTemplate(ctx context.Context, hc *http.Client, name, titleText, subtitleText string) (string, error) {
	b, _ := json.Marshal(map[string]string{"title": name})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, slidesBase+"/presentations", bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	var pres struct {
		ID     string `json:"presentationId"`
		Slides []struct {
			PageElements []struct {
				ObjectID string `json:"objectId"`
				Shape    struct {
					Placeholder struct {
						Type string `json:"type"`
					} `json:"placeholder"`
				} `json:"shape"`
			} `json:"pageElements"`
		} `json:"slides"`
	}
	if err := doJSON(hc, req, &pres); err != nil {
		return "", err
	}
	if pres.ID == "" {
		return "", errors.New("Google made the deck but returned no id")
	}
	var reqs []map[string]any
	if len(pres.Slides) > 0 {
		for _, el := range pres.Slides[0].PageElements {
			text := ""
			switch el.Shape.Placeholder.Type {
			case "CENTERED_TITLE", "TITLE":
				text = titleText
			case "SUBTITLE", "BODY":
				text = subtitleText
			}
			if text != "" {
				reqs = append(reqs, map[string]any{"insertText": map[string]any{"objectId": el.ObjectID, "text": text}})
			}
		}
	}
	if len(reqs) > 0 { // the starter text is a nicety: if it fails the deck still exists and can be edited
		ub, _ := json.Marshal(map[string]any{"requests": reqs})
		if ureq, err := http.NewRequestWithContext(ctx, http.MethodPost, slidesBase+"/presentations/"+url.PathEscape(pres.ID)+":batchUpdate", bytes.NewReader(ub)); err == nil {
			ureq.Header.Set("Content-Type", "application/json")
			_ = doJSON(hc, ureq, nil)
		}
	}
	return pres.ID, nil
}

// ImportPPTX uploads a PowerPoint file to the person's Drive and has Google convert it to a Slides deck.
func ImportPPTX(ctx context.Context, hc *http.Client, name string, pptx []byte) (string, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	meta, _ := json.Marshal(map[string]string{"name": name, "mimeType": slidesMime})
	mh := textproto.MIMEHeader{}
	mh.Set("Content-Type", "application/json; charset=UTF-8")
	w, _ := mw.CreatePart(mh)
	w.Write(meta)
	fh := textproto.MIMEHeader{}
	fh.Set("Content-Type", pptxMime)
	w, _ = mw.CreatePart(fh)
	w.Write(pptx)
	if err := mw.Close(); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		withQuery(uploadBase+"/files", url.Values{"uploadType": {"multipart"}, "fields": {"id"}, "supportsAllDrives": {"true"}}), &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "multipart/related; boundary="+mw.Boundary())
	var out struct {
		ID string `json:"id"`
	}
	if err := doJSON(hc, req, &out); err != nil {
		return "", err
	}
	if out.ID == "" {
		return "", errors.New("Google converted the file but returned no id")
	}
	return out.ID, nil
}
