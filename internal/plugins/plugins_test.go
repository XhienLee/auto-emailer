package plugins

import "testing"

const good = "// permissions: read:answers, attach, net:hooks.slack.com\nfunction beforeSend(ctx){return ctx}\nfunction afterSend(ctx){}"

func TestParseAndValidate(t *testing.T) {
	if err := Validate("x", good); err != nil {
		t.Fatal(err)
	}
	if h := Hooks(good); len(h) != 2 || h[0] != "beforeSend" {
		t.Fatalf("hooks: %v", h)
	}
	if !Has(good, "attach") || Has(good, "modify:email") || !Has(good, "net:") {
		t.Fatal("Has wrong")
	}
	if h := Hosts(good); len(h) != 1 || h[0] != "hooks.slack.com" {
		t.Fatalf("hosts: %v", h)
	}
	for name, code := range map[string]string{
		"no perms":     "function beforeSend(){}",
		"unknown perm": "// permissions: fs:read\nfunction beforeSend(){}",
		"bad host":     "// permissions: net:localhost\nfunction beforeSend(){}",
		"ip host":      "// permissions: net:10.0.0.1\nfunction beforeSend(){}",
		"no hook":      "// permissions: read:answers\nvar a=1",
	} {
		if Validate("x", code) == nil {
			t.Errorf("%s should be rejected", name)
		}
	}
	if Validate("", good) == nil {
		t.Error("empty name should be rejected")
	}
	if Fingerprint("a") == Fingerprint("a ") || len(Fingerprint("a")) != 64 {
		t.Fatal("fingerprint must change with any edit")
	}
}
