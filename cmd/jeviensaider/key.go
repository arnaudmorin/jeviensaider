package main

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"jeviensaider/internal/web"
)

// loadOrCreateKey reads the server's secret key from path, or creates the
// file with a new random key on first start. The key seals the time the
// creation form was shown and the links that confirm an event's creation:
// if it changes, links already sent stop working.
func loadOrCreateKey(path string) ([]byte, error) {
	key, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		key = make([]byte, web.KeySize)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) {
			return loadOrCreateKey(path) // another process made it first
		}
		if err != nil {
			return nil, fmt.Errorf("create server key: %w", err)
		}
		if _, err := f.Write(key); err != nil {
			f.Close()
			os.Remove(path)
			return nil, fmt.Errorf("write server key %s: %w", path, err)
		}
		if err := f.Close(); err != nil {
			os.Remove(path)
			return nil, fmt.Errorf("write server key %s: %w", path, err)
		}
		return key, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read server key: %w", err)
	}
	if len(key) != web.KeySize {
		return nil, fmt.Errorf("server key %s: %d bytes, want %d (delete the file to make a new key)", path, len(key), web.KeySize)
	}
	return key, nil
}
