package feedback

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// RandomDeviceID returns a cryptographically random, non-hardware device
// identifier (128 bits, lowercase hex). It never uses serial numbers, MAC
// addresses or user accounts.
func RandomDeviceID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// crypto/rand failure is essentially impossible on supported systems;
		// still return a non-empty random-looking value rather than a hardware ID.
		for i := range b {
			b[i] = byte(os.Getpid()) ^ byte(i*31+17)
		}
	}
	return hex.EncodeToString(b[:])
}

// LoadOrCreateDeviceID reads a persisted device id from path or creates one
// with 0600 permissions. If persistence fails it still returns a valid random
// id together with the error so the caller can continue without co-scheduling.
func LoadOrCreateDeviceID(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return RandomDeviceID(), nil
	}
	if raw, err := os.ReadFile(path); err == nil {
		if id := strings.TrimSpace(string(raw)); id != "" {
			return id, nil
		}
	}
	id := RandomDeviceID()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return id, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(id+"\n"), 0o600); err != nil {
		return id, err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		if raw, rerr := os.ReadFile(path); rerr == nil {
			if existing := strings.TrimSpace(string(raw)); existing != "" {
				return existing, nil
			}
		}
		return id, err
	}
	_ = os.Chmod(path, 0o600)
	return id, nil
}

// ValidateDeviceID rejects empty or control-character identifiers.
func ValidateDeviceID(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("device id is empty")
	}
	if len(id) > 128 {
		return errors.New("device id is too long")
	}
	for _, r := range id {
		if r <= 0x20 || r == 0x7f {
			return errors.New("device id contains whitespace or control characters")
		}
	}
	return nil
}
