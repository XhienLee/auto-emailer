// Package vault keeps the Google refresh token in the operating system keychain
// (Windows Credential Manager, macOS Keychain, Linux Secret Service).
package vault

import (
	"errors"
	"sync"

	"github.com/zalando/go-keyring"
)

const service = "AutoEmailer"

// In memory mode (tests and the fake Google server only) nothing touches the real keychain.
var (
	memMu sync.Mutex
	mem   map[string]string
)

// UseMemory switches to a throw-away in-memory store. Nothing is written to the keychain or to disk.
func UseMemory() {
	memMu.Lock()
	defer memMu.Unlock()
	mem = map[string]string{}
}

func Save(email, refreshToken string) error {
	memMu.Lock()
	defer memMu.Unlock()
	if mem != nil {
		mem[email] = refreshToken
		return nil
	}
	return keyring.Set(service, email, refreshToken)
}

func Load(email string) (string, error) {
	memMu.Lock()
	defer memMu.Unlock()
	if mem != nil {
		if v, ok := mem[email]; ok {
			return v, nil
		}
		return "", keyring.ErrNotFound
	}
	return keyring.Get(service, email)
}

func Delete(email string) error {
	memMu.Lock()
	defer memMu.Unlock()
	if mem != nil {
		delete(mem, email)
		return nil
	}
	err := keyring.Delete(service, email)
	if errors.Is(err, keyring.ErrNotFound) {
		return nil
	}
	return err
}
