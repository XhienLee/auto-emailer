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

	subject := CleanHeader(Render(j.Subject, ident, CleanHeader, lookup))
	if subject == "" {
		subject = "Thanks for your response"
	}
	text := Render(j.Body, CleanText, CleanText, lookup)
	htmlBody := `<div style="font-family:Arial,Helvetica,sans-serif;font-size:15px;line-height:1.5">` +
		Render(j.Body, HTMLText, HTMLText, lookup) + `</div>`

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
