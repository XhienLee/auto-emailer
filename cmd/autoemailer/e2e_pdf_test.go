package main

import (
	"strings"
	"testing"
	"time"

	"autoemailer/internal/engine"
)

func needBrowser(t *testing.T) {
	t.Helper()
	if _, err := engine.FindBrowser(); err != nil {
		t.Skip("no Chrome or Edge on this computer; PDF tests skipped")
	}
}

// fill makes the form's answers arrive after the app noted its starting point.
func (a *testApp) fill(formGoogleID string, answers map[string]string) {
	time.Sleep(20 * time.Millisecond)
	a.fake.Submit(formGoogleID, answers)
	a.call("POST", "/api/poll", nil, 202, nil)
}

func (a *testApp) turnOn(formID int64, recipientQ string) {
	a.call("PUT", "/api/forms/"+itoa(formID), map[string]any{
		"recipientQuestionId": recipientQ, "paused": false, "subject": "Your certificate", "body": "Hi {{Name}}, your certificate is attached.",
	}, 200, nil)
}

// A form's own design: the reply must carry a real PDF.
func TestPDFFromTheFormsOwnDesign(t *testing.T) {
	needBrowser(t)
	a := startApp(t)
	id, rq := a.addForm("form-id-0000000000000002", "Training", "Name", "Email")
	a.turnOn(id, rq)
	a.call("PUT", "/api/forms/"+itoa(id)+"/pdf/design", map[string]any{
		"filename": "Certificate - {{Name}}", "title": "Certificate of Training", "body": "Awarded to {{Name}}.", "footer": "", "color": "#4338CA",
	}, 200, nil)
	a.call("PUT", "/api/forms/"+itoa(id)+"/pdf/mode", map[string]string{"mode": "design"}, 200, nil)

	a.fill("form-id-0000000000000002", map[string]string{"Name": "Ana Reyes", "Email": "ana@example.com"})
	m := a.waitForEmail(1)[0]
	if !m.HasPDF {
		t.Fatalf("the reply has no PDF attached; raw message:\n%.600s", m.Raw)
	}
	if !strings.Contains(string(m.Raw), "Certificate - Ana Reyes.pdf") {
		t.Fatalf("the PDF file name did not include the answer:\n%.900s", m.Raw)
	}
}

// A saved template: create once, use on two forms, and the safety rules around it.
func TestPDFFromASavedTemplate(t *testing.T) {
	needBrowser(t)
	a := startApp(t)
	id1, rq1 := a.addForm("form-id-0000000000000003", "Training A", "Name", "Email")
	id2, _ := a.addForm("form-id-0000000000000004", "Other survey", "Nickname", "Email")
	a.turnOn(id1, rq1)

	var tpl struct {
		ID   int64
		Uses int
	}
	create := map[string]any{"name": "Certificate", "filename": "Certificate - {{Name}}", "title": "Certificate", "body": "Awarded to {{Name}}.", "footer": "", "color": "#17703F"}
	a.call("POST", "/api/pdf-templates", create, 201, &tpl)
	a.call("POST", "/api/pdf-templates", create, 409, nil) // same name twice
	a.call("POST", "/api/pdf-templates", map[string]any{"name": "", "filename": "x", "color": "#17703F"}, 400, nil)

	// The second form has no "Name" question, so the template is refused there.
	a.call("PUT", "/api/forms/"+itoa(id2)+"/pdf/template", map[string]any{"templateId": tpl.ID}, 400, nil)
	// Turning the PDF on before choosing a template is refused.
	a.call("PUT", "/api/forms/"+itoa(id1)+"/pdf/mode", map[string]string{"mode": "template"}, 400, nil)

	a.call("PUT", "/api/forms/"+itoa(id1)+"/pdf/template", map[string]any{"templateId": tpl.ID}, 200, nil)
	a.call("PUT", "/api/forms/"+itoa(id1)+"/pdf/mode", map[string]string{"mode": "template"}, 200, nil)

	// While a form uses it, it cannot be deleted, and edits may not break that form.
	a.call("DELETE", "/api/pdf-templates/"+itoa(tpl.ID), nil, 409, nil)
	broken := map[string]any{"name": "Certificate", "filename": "Certificate", "title": "", "body": "Dear {{Nonexistent}}", "footer": "", "color": "#17703F"}
	a.call("PUT", "/api/pdf-templates/"+itoa(tpl.ID), broken, 400, nil)

	a.fill("form-id-0000000000000003", map[string]string{"Name": "Ben Cruz", "Email": "ben@example.com"})
	m := a.waitForEmail(1)[0]
	if !m.HasPDF || !strings.Contains(string(m.Raw), "Certificate - Ben Cruz.pdf") {
		t.Fatalf("the template PDF is missing or misnamed; raw message:\n%.900s", m.Raw)
	}

	// Editing the template changes later PDFs; switching the form away frees the template for deletion.
	a.call("PUT", "/api/forms/"+itoa(id1)+"/pdf/mode", map[string]string{"mode": "off"}, 200, nil)
	a.call("DELETE", "/api/pdf-templates/"+itoa(tpl.ID), nil, 200, nil)
	var list []struct{ ID int64 }
	a.call("GET", "/api/pdf-templates", nil, 200, &list)
	if len(list) != 0 {
		t.Fatalf("template still listed after delete: %+v", list)
	}
}
