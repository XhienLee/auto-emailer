package engine

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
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
	Attach    []Attachment
}

// Attachment is a small file added by an approved plugin.
type Attachment struct {
	Name string
	Type string
	Data []byte
}

var badNameChars = regexp.MustCompile(`[^A-Za-z0-9._ -]`)

// SafeFileName keeps letters, digits, dot, dash, underscore and space, so a plugin cannot inject headers or paths.
func SafeFileName(n string) string {
	n = strings.Trim(badNameChars.ReplaceAllString(n, ""), " .")
	if len(n) > 80 {
		n = n[len(n)-80:]
	}
	if n == "" {
		n = "attachment.txt"
	}
	return n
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
	var alt bytes.Buffer
	aw := multipart.NewWriter(&alt)
	if err := addPart(aw, "text/plain", m.Text); err != nil {
		return nil, err
	}
	if m.HTML != "" {
		if err := addPart(aw, "text/html", m.HTML); err != nil {
			return nil, err
		}
	}
	if err := aw.Close(); err != nil {
		return nil, err
	}
	ctype := "multipart/alternative; boundary=" + aw.Boundary()
	body := alt
	if len(m.Attach) > 0 {
		var mixed bytes.Buffer
		xw := multipart.NewWriter(&mixed)
		h := textproto.MIMEHeader{}
		h.Set("Content-Type", ctype)
		pw, err := xw.CreatePart(h)
		if err != nil {
			return nil, err
		}
		pw.Write(alt.Bytes())
		for _, a := range m.Attach {
			name := SafeFileName(a.Name)
			ah := textproto.MIMEHeader{}
			ah.Set("Content-Type", a.Type+"; name=\""+name+"\"")
			ah.Set("Content-Disposition", "attachment; filename=\""+name+"\"")
			ah.Set("Content-Transfer-Encoding", "base64")
			w, err := xw.CreatePart(ah)
			if err != nil {
				return nil, err
			}
			enc := base64.StdEncoding.EncodeToString(a.Data)
			for len(enc) > 76 {
				w.Write([]byte(enc[:76] + "\r\n"))
				enc = enc[76:]
			}
			w.Write([]byte(enc + "\r\n"))
		}
		if err := xw.Close(); err != nil {
			return nil, err
		}
		ctype = "multipart/mixed; boundary=" + xw.Boundary()
		body = mixed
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
	hdr("Content-Type", ctype)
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
