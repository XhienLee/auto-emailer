package engine

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/textproto"
	"regexp"
	"strings"
	"time"
)

type Message struct {
	From      string
	To        string
	Subject   string
	Text      string
	HTML      string
	Date      time.Time
	MessageID string // without angle brackets
}

var domainRe = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)

// NewMessageID makes a unique id for the Message-ID header using the sender's domain.
func NewMessageID(sender string) string {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		panic("crypto/rand failed: " + err.Error())
	}
	domain := "autoemailer.local"
	if at := strings.LastIndex(sender, "@"); at >= 0 && domainRe.MatchString(sender[at+1:]) {
		domain = sender[at+1:]
	}
	return hex.EncodeToString(b) + "@" + domain
}

// BuildMIME assembles a multipart/alternative email (plain text plus HTML). Header values are checked for
// line breaks; the subject is encoded with RFC 2047 when it has non-ASCII characters.
func BuildMIME(m Message) ([]byte, error) {
	for name, v := range map[string]string{"From": m.From, "To": m.To, "Subject": m.Subject, "Message-ID": m.MessageID} {
		if strings.ContainsAny(v, "\r\n\x00") {
			return nil, fmt.Errorf("%s header contains a line break", name)
		}
	}
	if m.Date.IsZero() {
		m.Date = time.Now()
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if err := addPart(mw, "text/plain", m.Text); err != nil {
		return nil, err
	}
	if m.HTML != "" {
		if err := addPart(mw, "text/html", m.HTML); err != nil {
			return nil, err
		}
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	hdr := func(k, v string) { out.WriteString(k + ": " + v + "\r\n") }
	hdr("From", m.From)
	hdr("To", m.To)
	hdr("Subject", mime.QEncoding.Encode("utf-8", m.Subject))
	hdr("Date", m.Date.Format(time.RFC1123Z))
	if m.MessageID != "" {
		hdr("Message-ID", "<"+m.MessageID+">")
	}
	hdr("MIME-Version", "1.0")
	hdr("Auto-Submitted", "auto-replied") // RFC 3834: tells other auto-responders not to answer back
	hdr("Content-Type", "multipart/alternative; boundary="+mw.Boundary())
	out.WriteString("\r\n")
	out.Write(body.Bytes())
	return out.Bytes(), nil
}

func addPart(mw *multipart.Writer, ctype, content string) error {
	h := textproto.MIMEHeader{}
	h.Set("Content-Type", ctype+"; charset=utf-8")
	h.Set("Content-Transfer-Encoding", "quoted-printable")
	w, err := mw.CreatePart(h)
	if err != nil {
		return err
	}
	qp := quotedprintable.NewWriter(w)
	if _, err := qp.Write([]byte(content)); err != nil {
		return err
	}
	return qp.Close()
}
