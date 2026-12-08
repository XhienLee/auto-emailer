package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"autoemailer/internal/plugins"
	"autoemailer/internal/store"
)

func pluginAPI(t *testing.T) http.Handler {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return (&Server{Store: st}).Handler()
}

func call(h http.Handler, method, path, body string) (int, map[string]any) {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return w.Code, m
}

func TestPluginLifecycleRequiresApprovalOfExactCode(t *testing.T) {
	h := pluginAPI(t)
	code := "// permissions: read:answers\nfunction onResponse(ctx){log('x')}"
	body, _ := json.Marshal(map[string]string{"name": "P", "code": code})
	if c, m := call(h, "POST", "/api/plugins", string(body)); c != 201 || m["status"] != "new" {
		t.Fatalf("add: %d %v", c, m)
	}
	if c, _ := call(h, "PUT", "/api/plugins/1/enabled", `{"enabled":true}`); c != 409 {
		t.Fatalf("an unapproved plugin must not turn on, got %d", c)
	}
	if c, _ := call(h, "POST", "/api/plugins/1/approve", `{"fingerprint":"nope"}`); c != 409 {
		t.Fatalf("a wrong fingerprint must be refused, got %d", c)
	}
	if c, _ := call(h, "POST", "/api/plugins/1/approve", `{"fingerprint":"`+plugins.Fingerprint(code)+`"}`); c != 200 {
		t.Fatalf("approve: %d", c)
	}
	if c, _ := call(h, "PUT", "/api/plugins/1/enabled", `{"enabled":true}`); c != 200 {
		t.Fatalf("enable: %d", c)
	}
	edited, _ := json.Marshal(map[string]string{"name": "P", "code": code + "\n// sneaky"})
	c, m := call(h, "PUT", "/api/plugins/1", string(edited))
	if c != 200 || m["status"] != "changed" || m["enabled"] != false || m["approvedCode"] != code {
		t.Fatalf("an edit must remove approval and stop it running: %d %v", c, m)
	}
	if c, _ := call(h, "POST", "/api/plugins/1/reject", ``); c != 200 {
		t.Fatalf("reject: %d", c)
	}
	bad, _ := json.Marshal(map[string]string{"name": "Q", "code": "function onResponse(){}"})
	if c, m := call(h, "POST", "/api/plugins", string(bad)); c != 400 || !strings.Contains(m["error"].(string), "permissions") {
		t.Fatalf("missing permissions line must be refused: %d %v", c, m)
	}
	if c, _ := call(h, "DELETE", "/api/plugins/1", ``); c != 200 {
		t.Fatalf("delete: %d", c)
	}
}

func TestNetPluginNeedsTheDomainTypedToApprove(t *testing.T) {
	h := pluginAPI(t)
	code := "// permissions: read:answers, net:hooks.slack.com\nfunction afterSend(ctx){}"
	body, _ := json.Marshal(map[string]string{"name": "N", "code": code})
	call(h, "POST", "/api/plugins", string(body))
	fp := plugins.Fingerprint(code)
	for _, hosts := range []string{`[]`, `["evil.com"]`} {
		if c, m := call(h, "POST", "/api/plugins/1/approve", `{"fingerprint":"`+fp+`","hosts":`+hosts+`}`); c != 400 || !strings.Contains(m["error"].(string), "hooks.slack.com") {
			t.Fatalf("hosts %s must be refused: %d %v", hosts, c, m)
		}
	}
	if c, _ := call(h, "POST", "/api/plugins/1/approve", `{"fingerprint":"`+fp+`","hosts":[" Hooks.Slack.com "]}`); c != 200 {
		t.Fatalf("typed domain (any case) should approve, got %d", c)
	}
}

func TestDeveloperSwitchCannotHidePluginsThatAreInstalled(t *testing.T) {
	h := pluginAPI(t)
	if c, _ := call(h, "PUT", "/api/developer", `{"enabled":true}`); c != 200 {
		t.Fatal("enable failed")
	}
	body, _ := json.Marshal(map[string]string{"name": "P", "code": "// permissions: read:answers\nfunction onResponse(){}"})
	call(h, "POST", "/api/plugins", string(body))
	if c, _ := call(h, "PUT", "/api/developer", `{"enabled":false}`); c != 409 {
		t.Fatalf("must refuse to hide while plugins exist, got %d", c)
	}
	call(h, "DELETE", "/api/plugins/1", ``)
	if c, _ := call(h, "PUT", "/api/developer", `{"enabled":false}`); c != 200 {
		t.Fatal("should hide once no plugins remain")
	}
}
