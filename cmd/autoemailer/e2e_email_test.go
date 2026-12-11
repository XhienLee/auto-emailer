package main

import "testing"

// Saved emails: create, reuse the name rules, edit, delete.
func TestEmailTemplates(t *testing.T) {
	a := startApp(t)
	var tpl struct {
		ID      int64
		Name    string
		Subject string
	}
	in := map[string]any{"name": "Thank you", "subject": "Thanks, {{Name}}", "body": "Hi {{Name}},\n\nThanks for your response."}
	a.call("POST", "/api/email-templates", in, 201, &tpl)
	if tpl.ID == 0 || tpl.Name != "Thank you" {
		t.Fatalf("created template = %+v", tpl)
	}
	a.call("POST", "/api/email-templates", map[string]any{"name": "thank YOU", "subject": "x", "body": "y"}, 409, nil) // names ignore case
	a.call("POST", "/api/email-templates", map[string]any{"name": "", "subject": "x", "body": "y"}, 400, nil)
	a.call("POST", "/api/email-templates", map[string]any{"name": "Empty subject", "subject": "  \n ", "body": "y"}, 400, nil)
	a.call("POST", "/api/email-templates", map[string]any{"name": "Empty body", "subject": "x", "body": "   "}, 400, nil)

	// Line breaks sneaked into the subject must never become extra mail headers.
	var odd struct{ Subject string }
	a.call("POST", "/api/email-templates", map[string]any{"name": "Sneaky", "subject": "Hi\r\nBcc: someone@example.com", "body": "y"}, 201, &odd)
	if odd.Subject != "Hi Bcc: someone@example.com" {
		t.Fatalf("subject kept a line break: %q", odd.Subject)
	}

	in["subject"] = "Thank you, {{Name}}"
	a.call("PUT", "/api/email-templates/"+itoa(tpl.ID), in, 200, &tpl)
	if tpl.Subject != "Thank you, {{Name}}" {
		t.Fatalf("not updated: %+v", tpl)
	}
	a.call("PUT", "/api/email-templates/99999", in, 404, nil)

	var list []struct{ ID int64 }
	a.call("GET", "/api/email-templates", nil, 200, &list)
	if len(list) != 2 {
		t.Fatalf("listed %d templates, want 2", len(list))
	}
	a.call("DELETE", "/api/email-templates/"+itoa(tpl.ID), nil, 200, nil)
	a.call("DELETE", "/api/email-templates/"+itoa(tpl.ID), nil, 404, nil)
}
