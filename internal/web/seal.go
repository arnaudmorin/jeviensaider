package web

import (
	"bytes"
	"compress/flate"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

// KeySize is the length of the server key (Config.Key), in bytes.
const KeySize = 32

// errBadToken is returned for a token that cannot be opened: forged,
// damaged, expired, or made for another purpose.
var errBadToken = errors.New("invalid or expired token")

// sealer turns small values into tokens that only this server can read and
// that no one can forge: AES-256-GCM with the server key. Pending state (the
// time the creation form was shown, an event waiting for its e-mail
// confirmation) travels in such tokens instead of the database.
type sealer struct {
	key  []byte
	aead cipher.AEAD
}

func newSealer(key []byte) (*sealer, error) {
	if len(key) != KeySize {
		return nil, fmt.Errorf("server key: %d bytes, want %d", len(key), KeySize)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &sealer{key: key, aead: aead}, nil
}

// envelope is what a token holds, before compression and encryption.
type envelope struct {
	Purpose string          `json:"p"`
	Expires int64           `json:"e"` // Unix seconds
	Data    json.RawMessage `json:"d"`
}

// seal returns a URL-safe token holding v, for purpose, valid until expires.
func (s *sealer) seal(purpose string, v any, expires time.Time) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	plain, err := json.Marshal(envelope{Purpose: purpose, Expires: expires.Unix(), Data: data})
	if err != nil {
		return "", err
	}
	var z bytes.Buffer
	fw, _ := flate.NewWriter(&z, flate.BestCompression)
	fw.Write(plain)
	fw.Close()
	nonce := make([]byte, s.aead.NonceSize(), s.aead.NonceSize()+z.Len()+s.aead.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(s.aead.Seal(nonce, nonce, z.Bytes(), []byte(purpose))), nil
}

// maxTokenLen bounds the work done on a token sent by a visitor.
const maxTokenLen = 16 << 10

// open reads a token made by seal for purpose into v. It fails with
// errBadToken if the token was not made by this server for this purpose, or
// if it expired before now.
func (s *sealer) open(purpose, tok string, now time.Time, v any) error {
	if len(tok) > maxTokenLen {
		return errBadToken
	}
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil || len(raw) < s.aead.NonceSize() {
		return errBadToken
	}
	n := s.aead.NonceSize()
	z, err := s.aead.Open(nil, raw[:n], raw[n:], []byte(purpose))
	if err != nil {
		return errBadToken
	}
	plain, err := io.ReadAll(io.LimitReader(flate.NewReader(bytes.NewReader(z)), maxTokenLen*4))
	if err != nil {
		return errBadToken
	}
	var env envelope
	if err := json.Unmarshal(plain, &env); err != nil || env.Purpose != purpose || now.Unix() >= env.Expires {
		return errBadToken
	}
	if err := json.Unmarshal(env.Data, v); err != nil {
		return errBadToken
	}
	return nil
}

// derive returns a URL-safe secret computed from the server key and msg:
// the same msg always gives the same secret, and no one can compute it
// without the key.
func (s *sealer) derive(msg string) string {
	m := hmac.New(sha256.New, s.key)
	m.Write([]byte(msg))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// randomID returns n random bytes, URL-safe encoded.
func randomID(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
