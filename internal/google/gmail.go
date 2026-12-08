package google

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
)

var gmailSendURL = "https://gmail.googleapis.com/gmail/v1/users/me/messages/send"

// SendRaw sends one complete RFC 5322 message as the signed-in user and returns Gmail's message id.
func SendRaw(ctx context.Context, hc *http.Client, raw []byte) (string, error) {
	body, err := json.Marshal(map[string]string{"raw": base64.RawURLEncoding.EncodeToString(raw)})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, gmailSendURL, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	var out struct {
		ID string `json:"id"`
	}
	if err := doJSON(hc, req, &out); err != nil {
		return "", err
	}
	if out.ID == "" {
		return "", errors.New("Gmail accepted the message but returned no id")
	}
	return out.ID, nil
}
