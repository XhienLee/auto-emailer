// Package plugins parses plugin source and computes the fingerprint a person approves.
// It never runs code; see engine.Runner for the sandbox.
package plugins

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
)

const MaxCodeBytes = 20000

var (
	permLine = regexp.MustCompile(`(?m)^//\s*permissions:\s*(.+)$`)
	hookRe   = regexp.MustCompile(`function\s+(onResponse|beforeSend|afterSend)\s*\(`)
	hostRe   = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?\.)+[a-z]{2,}$`)
)

// Fixed permissions. net:<host> is the only parameterised one.
var Fixed = []string{"read:answers", "modify:email", "attach"}

// Fingerprint is the SHA-256 of the exact code. Approval is tied to it, so any edit removes approval.
func Fingerprint(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

// Permissions returns the declared permissions in order, lower-cased.
func Permissions(code string) []string {
	m := permLine.FindStringSubmatch(code)
	if m == nil {
		return nil
	}
	var out []string
	for _, p := range strings.Split(m[1], ",") {
		if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// Hooks returns which hook functions the code defines, without duplicates.
func Hooks(code string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range hookRe.FindAllStringSubmatch(code, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

// Has reports whether code declares a permission, or any net: permission when perm is "net:".
func Has(code, perm string) bool {
	for _, p := range Permissions(code) {
		if p == perm || (perm == "net:" && strings.HasPrefix(p, "net:")) {
			return true
		}
	}
	return false
}

// Hosts returns the hosts a plugin may send data to.
func Hosts(code string) []string {
	var out []string
	for _, p := range Permissions(code) {
		if strings.HasPrefix(p, "net:") {
			out = append(out, strings.TrimPrefix(p, "net:"))
		}
	}
	return out
}

// Validate checks a plugin before it is saved. The messages are shown to the person.
func Validate(name, code string) error {
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("Give the plugin a name.")
	}
	if len(name) > 80 {
		return fmt.Errorf("The name is too long.")
	}
	if len(code) > MaxCodeBytes {
		return fmt.Errorf("The code is too long (limit %d characters).", MaxCodeBytes)
	}
	perms := Permissions(code)
	if len(perms) == 0 {
		return fmt.Errorf("Add a first line listing what it may do, for example // permissions: read:answers")
	}
	for _, p := range perms {
		ok := strings.HasPrefix(p, "net:") && hostRe.MatchString(strings.TrimPrefix(p, "net:"))
		for _, f := range Fixed {
			ok = ok || p == f
		}
		if !ok {
			return fmt.Errorf("Unknown permission “%s”. Allowed: read:answers, modify:email, attach, net:domain.com", p)
		}
	}
	if len(Hooks(code)) == 0 {
		return fmt.Errorf("Define at least one function: onResponse, beforeSend or afterSend.")
	}
	return nil
}
