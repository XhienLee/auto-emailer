// Package engine turns form responses into emails: rendering, MIME building, polling and sending.
package engine

import (
	"errors"
	"html"
	"net/mail"
	"regexp"
	"strings"
	"unicode"
)

var tokenRe = regexp.MustCompile(`\{\{\s*([^{}]+?)\s*\}\}`)

// Tokens returns the distinct {{names}} used in a template, in order of first use.
func Tokens(tpl string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range tokenRe.FindAllStringSubmatch(tpl, -1) {
		k := strings.ToLower(strings.TrimSpace(m[1]))
		if !seen[k] {
			seen[k] = true
			out = append(out, strings.TrimSpace(m[1]))
		}
	}
	return out
}

// Render replaces each {{name}} with val(lookup(name)). Template text between tokens goes through lit.
// Answers are always untrusted, so val must neutralise them for the target format.
func Render(tpl string, lit, val func(string) string, lookup func(string) string) string {
	var b strings.Builder
	last := 0
	for _, m := range tokenRe.FindAllStringSubmatchIndex(tpl, -1) {
		b.WriteString(lit(tpl[last:m[0]]))
		b.WriteString(val(lookup(tpl[m[2]:m[3]])))
		last = m[1]
	}
	b.WriteString(lit(tpl[last:]))
	return b.String()
}

func normNL(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func isBidi(r rune) bool {
	return (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) || r == 0x200e || r == 0x200f
}

// CleanText is for plain-text bodies: keeps newlines and tabs, drops control and direction-override
// characters, and caps the length at 2000 characters.
func CleanText(s string) string {
	s = normNL(s)
	var b strings.Builder
	n := 0
	for _, r := range s {
		if r == '\n' || r == '\t' || (r >= 0x20 && r != 0x7f && !(r >= 0x80 && r < 0xa0) && !isBidi(r)) {
			b.WriteRune(r)
			n++
		}
		if n >= 2000 {
			break
		}
	}
	return b.String()
}

// CleanHeader is for anything that goes into an email header: no line breaks or control characters
// (this is what stops header injection), one line, 200 characters at most.
func CleanHeader(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || isBidi(r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			r = ' '
		}
		b.WriteRune(r)
	}
	out := strings.Join(strings.Fields(b.String()), " ")
	if rs := []rune(out); len(rs) > 200 {
		out = string(rs[:200])
	}
	return out
}

// HTMLText escapes text for an HTML email body and turns line breaks into <br>.
func HTMLText(s string) string {
	return strings.ReplaceAll(html.EscapeString(CleanText(s)), "\n", "<br>\n")
}

var (
	ErrNoRecipient  = errors.New("no recipient")
	ErrBadRecipient = errors.New("bad recipient")
)

// ValidateRecipient accepts one plain address and nothing else: no names, lists, quotes or line breaks.
func ValidateRecipient(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", ErrNoRecipient
	}
	if len(s) > 254 || strings.ContainsAny(s, "\r\n\x00<>,;\"") {
		return "", ErrBadRecipient
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s {
		return "", ErrBadRecipient
	}
	at := strings.LastIndex(s, "@")
	if at < 1 || !strings.Contains(s[at+1:], ".") || strings.HasSuffix(s, ".") {
		return "", ErrBadRecipient
	}
	return s, nil
}
