package engine

import (
	"strings"
	"time"

	"autoemailer/internal/store"
)

// Prepared is a ready-to-send message plus the cleaned values shown in the Activity log.
type Prepared struct {
	Msg     Message
	To      string
	Subject string
}

func shorten(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// Prepare renders the template for one response. If the response cannot be emailed it returns a plain-English
// skip reason (and the cleaned recipient text for the log).
func Prepare(j *store.Job, from string, now time.Time) (Prepared, string) {
	rawTo := j.Answers[j.RecipientQ]
	if j.ToOverride != "" {
		rawTo = j.ToOverride // typed in Activity by the person, not by a plugin or the form
	}
	to, err := ValidateRecipient(rawTo)
	if err != nil {
		if err == ErrNoRecipient {
			return Prepared{}, "This response has no email address."
		}
		shown := shorten(CleanHeader(rawTo), 60)
		return Prepared{To: shown}, "The address looks wrong: " + shown
	}

	byTitle := map[string]string{}
	for _, q := range j.Questions {
		byTitle[strings.ToLower(strings.TrimSpace(q.Title))] = q.ID
	}
	lookup := func(title string) string {
		return j.Answers[byTitle[strings.ToLower(strings.TrimSpace(title))]]
	}
	ident := func(s string) string { return s }

	tplSubject, tplBody := PickEmail(j)
	subject := CleanHeader(Render(tplSubject, ident, CleanHeader, lookup))
	if subject == "" {
		subject = "Thanks for your response"
	}
	text := Render(tplBody, CleanText, CleanText, lookup)
	htmlBody := `<div style="font-family:Arial,Helvetica,sans-serif;font-size:15px;line-height:1.5">` +
		Render(tplBody, HTMLText, HTMLText, lookup) + `</div>`

	return Prepared{
		Msg: Message{
			From: from, To: to, Subject: subject, Text: text, HTML: htmlBody,
			Date: now, MessageID: NewMessageID(from),
		},
		To:      to,
		Subject: subject,
	}, ""
}

// PrepareTest builds a test email to the account owner using placeholder answers.
func PrepareTest(f *store.Form, own string, now time.Time) (Prepared, string) {
	answers := map[string]string{}
	for _, q := range f.Questions {
		answers[q.ID] = "[" + q.Title + "]"
	}
	answers[f.RecipientQ] = own
	j := &store.Job{
		FormTitle: f.Title, RecipientQ: f.RecipientQ, Questions: f.Questions,
		Subject: "[Test] " + f.Subject, Body: f.Body, Answers: answers,
	}
	return Prepare(j, own, now)
}

// MatchRule reports whether one answer satisfies a rule. Comparison ignores case and surrounding spaces.
// A multiple-choice answer arrives as "A, B", so "is" matches if any one choice equals the value.
func MatchRule(r store.Rule, answer string) bool {
	a := strings.ToLower(strings.TrimSpace(answer))
	v := strings.ToLower(strings.TrimSpace(r.Value))
	if v == "" {
		return false
	}
	switch r.Op {
	case "contains":
		return strings.Contains(a, v)
	case "is", "isnot":
		is := a == v
		for _, part := range strings.Split(a, ",") {
			if strings.TrimSpace(part) == v {
				is = true
			}
		}
		return is == (r.Op == "is")
	}
	return false
}

// PickEmail returns the subject and body to use: the first matching rule's, else the form's main email.
func PickEmail(j *store.Job) (subject, body string) {
	for _, r := range j.Rules {
		if MatchRule(r, j.Answers[r.QuestionID]) {
			return r.Subject, r.Body
		}
	}
	return j.Subject, j.Body
}
