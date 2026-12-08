package google

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

var formsBase = "https://forms.googleapis.com/v1/forms"

type Question struct {
	ID    string
	Title string
}

type Form struct {
	ID        string
	Title     string
	Questions []Question
}

// Response is one submitted answer set.
type Response struct {
	ID           string
	SubmittedRaw string
	Submitted    time.Time
	Respondent   string            // only when the form collects email addresses
	Answers      map[string]string // question id -> text (several answers joined with ", ")
}

var (
	ErrPublicLink = errors.New("That is the link people fill in. Open the form for editing and copy that link instead (it contains /edit).")
	ErrBadLink    = errors.New("That does not look like a Google Forms link.")
)

var (
	linkRe = regexp.MustCompile(`docs\.google\.com/forms/(?:u/\d+/)?d/(e/)?([A-Za-z0-9_-]+)`)
	idRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{20,}$`)
)

// ParseFormID accepts an edit link or a bare form id. Public "viewform" links use a different id that the API rejects.
func ParseFormID(s string) (string, error) {
	s = strings.TrimSpace(s)
	if idRe.MatchString(s) {
		return s, nil
	}
	m := linkRe.FindStringSubmatch(s)
	if m == nil {
		return "", ErrBadLink
	}
	if m[1] == "e/" {
		return "", ErrPublicLink
	}
	return m[2], nil
}

type formJSON struct {
	FormID string `json:"formId"`
	Info   struct {
		Title         string `json:"title"`
		DocumentTitle string `json:"documentTitle"`
	} `json:"info"`
	Items []struct {
		Title        string `json:"title"`
		QuestionItem *struct {
			Question struct {
				QuestionID string `json:"questionId"`
			} `json:"question"`
		} `json:"questionItem"`
	} `json:"items"`
}

// GetForm reads the form's title and its questions. Grid and multi-question groups are not supported yet.
func GetForm(ctx context.Context, hc *http.Client, formID string) (*Form, error) {
	var fj formJSON
	if err := get(ctx, hc, formsBase+"/"+url.PathEscape(formID), &fj); err != nil {
		return nil, err
	}
	f := &Form{ID: formID, Title: fj.Info.Title}
	if f.Title == "" {
		f.Title = fj.Info.DocumentTitle
	}
	if f.Title == "" {
		f.Title = "Untitled form"
	}
	for _, it := range fj.Items {
		if it.QuestionItem == nil || it.QuestionItem.Question.QuestionID == "" {
			continue
		}
		title := strings.TrimSpace(it.Title)
		if title == "" {
			title = "Question " + it.QuestionItem.Question.QuestionID
		}
		f.Questions = append(f.Questions, Question{ID: it.QuestionItem.Question.QuestionID, Title: title})
	}
	return f, nil
}

type respListJSON struct {
	Responses []struct {
		ResponseID        string                `json:"responseId"`
		CreateTime        string                `json:"createTime"`
		LastSubmittedTime string                `json:"lastSubmittedTime"`
		RespondentEmail   string                `json:"respondentEmail"`
		Answers           map[string]answerJSON `json:"answers"`
	} `json:"responses"`
	NextPageToken string `json:"nextPageToken"`
}

type answerJSON struct {
	TextAnswers *struct {
		Answers []struct {
			Value string `json:"value"`
		} `json:"answers"`
	} `json:"textAnswers"`
	FileUploadAnswers *struct {
		Answers []struct {
			FileName string `json:"fileName"`
		} `json:"answers"`
	} `json:"fileUploadAnswers"`
}

func (a answerJSON) text() string {
	var parts []string
	if a.TextAnswers != nil {
		for _, x := range a.TextAnswers.Answers {
			parts = append(parts, x.Value)
		}
	}
	if a.FileUploadAnswers != nil {
		for _, x := range a.FileUploadAnswers.Answers {
			parts = append(parts, "(file: "+x.FileName+")")
		}
	}
	return strings.Join(parts, ", ")
}

// ListResponses returns responses submitted at or after since (an RFC 3339 time), oldest first.
func ListResponses(ctx context.Context, hc *http.Client, formID, since string) ([]Response, error) {
	var out []Response
	token := ""
	for page := 0; page < 20; page++ {
		q := url.Values{}
		if since != "" {
			q.Set("filter", "timestamp >= "+since)
		}
		if token != "" {
			q.Set("pageToken", token)
		}
		var rl respListJSON
		if err := get(ctx, hc, withQuery(formsBase+"/"+url.PathEscape(formID)+"/responses", q), &rl); err != nil {
			return nil, err
		}
		for _, r := range rl.Responses {
			raw := r.LastSubmittedTime
			if raw == "" {
				raw = r.CreateTime
			}
			t, _ := time.Parse(time.RFC3339Nano, raw)
			resp := Response{ID: r.ResponseID, SubmittedRaw: raw, Submitted: t, Respondent: r.RespondentEmail, Answers: map[string]string{}}
			for qid, a := range r.Answers {
				resp.Answers[qid] = a.text()
			}
			out = append(out, resp)
		}
		if rl.NextPageToken == "" {
			break
		}
		token = rl.NextPageToken
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Submitted.Before(out[j].Submitted) })
	return out, nil
}
