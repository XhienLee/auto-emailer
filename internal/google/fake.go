package google

import (
	"fmt"
	"net"
	"net/url"
	"strings"

	"golang.org/x/oauth2"
)

// UseFake points every Google address at a fake server on this computer, for tests and offline demos
// (see internal/fakegoogle). Only a loopback address is accepted, so this can never send a real
// token or email anywhere else. Call it before NewAuth.
func UseFake(base string) error {
	base = strings.TrimRight(base, "/")
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" || u.Host == "" {
		return fmt.Errorf("fake Google address must look like http://127.0.0.1:PORT, got %q", base)
	}
	if ip := net.ParseIP(u.Hostname()); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("fake Google address must be on this computer (127.0.0.1), got %q", u.Hostname())
	}
	formsBase = base + "/forms/v1/forms"
	gmailSendURL = base + "/gmail/v1/users/me/messages/send"
	userinfoURL = base + "/userinfo"
	revokeURL = base + "/revoke"
	driveBase = base + "/drive/v3"
	uploadBase = base + "/upload/drive/v3"
	slidesBase = base + "/slides/v1"
	authEndpoint = oauth2.Endpoint{AuthURL: base + "/auth", TokenURL: base + "/token"}
	return nil
}
