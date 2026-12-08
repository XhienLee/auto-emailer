// Package vault keeps the Google refresh token in the operating system keychain
// (Windows Credential Manager, macOS Keychain, Linux Secret Service).
package vault

import (
	"errors"

	"github.com/zalando/go-keyring"
)

const service = "AutoEmailer"

func Save(email, refreshToken string) error { return keyring.Set(service, email, refreshToken) }

func Load(email string) (string, error) { return keyring.Get(service, email) }

func Delete(email string) error {
	err := keyring.Delete(service, email)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}
