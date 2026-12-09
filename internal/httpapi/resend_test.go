package httpapi

import (
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"autoemailer/internal/store"
)

func resendServer(t *testing.T) (http.Handler, *store.Store, int64) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "d.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	f := &store.Form{GoogleID: "g", Title: "W", RecipientQ: "e", Checkpoint: "2026-12-01T00:00:00Z",
		Questions: []store.Question{{ID: "e", Title: "Email"}}, Subject: "s", Body: "b"}
	if err := st.AddForm(f); err != nil {
		t.Fatal(err)
	}
	if _, err := st.IngestResponses(f.ID, []store.Incoming{{ID: "r1", SubmittedRaw: "2026-12-02T00:00:00Z", Answers: map[string]string{"e": "maya@gmial"}}}, ""); err != nil {
		t.Fatal(err)
	}
	id, _, _ := st.ClaimNext(time.Now().Unix())
	_ = st.MarkSkipped(id, "The address looks wrong: maya@gmial", "maya@gmial")
	return (&Server{Store: st}).Handler(), st, id
}

func TestResendToValidatesAndQueues(t *testing.T) {
	h, st, id := resendServer(t)
	path := "/api/sends/" + strconv.FormatInt(id, 10) + "/resend-to"
	for name, body := range map[string]string{
		"empty":     `{"to":""}`,
		"two":       `{"to":"a@b.co, c@d.co"}`,
		"injection": `{"to":"a@b.co\r\nBcc: x@y.co"}`,
		"no domain": `{"to":"maya@gmail"}`,
	} {
		if c, m := call(h, "POST", path, body); c != 400 || m["error"] == nil {
			t.Errorf("%s: want 400 with a message, got %d %v", name, c, m)
		}
	}
	if rows, _ := st.ListSends("skipped", 5); len(rows) != 1 {
		t.Fatal("a refused address must leave the email as it was")
	}
	if c, m := call(h, "POST", "/api/sends/99/resend-to", `{"to":"a@b.co"}`); c != 409 {
		t.Fatalf("unknown send: %d %v", c, m)
	}
	if c, m := call(h, "POST", path, `{"to":"  maya@gmail.com "}`); c != 200 || m["to"] != "maya@gmail.com" {
		t.Fatalf("fix: %d %v", c, m)
	}
	rows, _ := st.ListSends("pending", 5)
	if len(rows) != 1 || rows[0].To != "maya@gmail.com" || rows[0].FixedFrom != "maya@gmial" {
		t.Fatalf("queued: %+v", rows)
	}
	if c, m := call(h, "POST", path, `{"to":"other@example.com"}`); c != 409 || !strings.Contains(m["error"].(string), "failed or were skipped") {
		t.Fatalf("a queued or sent email can't be redirected: %d %v", c, m)
	}
}
