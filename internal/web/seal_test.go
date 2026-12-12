package web

import (
	"strings"
	"testing"
	"time"
)

func TestSeal(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	s, err := newSealer([]byte(strings.Repeat("a", KeySize)))
	if err != nil {
		t.Fatal(err)
	}
	in := pendingEvent{Title: "Fête", Description: strings.Repeat("Rendez-vous au stand accueil. ", 60), AdminEmail: "orga@example.org", Nonce: "n1"}
	tok, err := s.seal(purposeConfirm, in, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(tok) > 1000 {
		t.Errorf("token of %d characters: the description is not compressed", len(tok))
	}
	if strings.Contains(tok, "orga") {
		t.Error("the token shows its content")
	}
	var out pendingEvent
	if err := s.open(purposeConfirm, tok, now, &out); err != nil || out != in {
		t.Fatalf("round trip: %+v %v", out, err)
	}

	// Another purpose, expired, damaged, another key: all refused.
	if s.open(purposeCaptcha, tok, now, &out) == nil {
		t.Error("token opened for another purpose")
	}
	if s.open(purposeConfirm, tok, now.Add(time.Hour), &out) == nil {
		t.Error("expired token accepted")
	}
	b := []byte(tok)
	b[len(b)/2] ^= 1
	if s.open(purposeConfirm, string(b), now, &out) == nil {
		t.Error("damaged token accepted")
	}
	other, _ := newSealer([]byte(strings.Repeat("b", KeySize)))
	if other.open(purposeConfirm, tok, now, &out) == nil {
		t.Error("token opened with another key")
	}
	for _, bad := range []string{"", "!!", "AAAA", strings.Repeat("A", maxTokenLen+1)} {
		if s.open(purposeConfirm, bad, now, &out) == nil {
			t.Errorf("%.10q accepted", bad)
		}
	}

	// derive depends on the key and the message only.
	if s.derive("x") != s.derive("x") || s.derive("x") == s.derive("y") || s.derive("x") == other.derive("x") {
		t.Error("derive")
	}
	if _, err := newSealer([]byte("short")); err == nil {
		t.Error("short key accepted")
	}
}
