package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"jeviensaider/internal/model"
)

func TestCreateConfirmedEvent(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	exp := now.Add(24 * time.Hour)

	ev := model.Event{Title: "Fête", AdminEmail: "a@example.org", AdminToken: "tok1"}
	if err := s.CreateConfirmedEvent(ctx, &ev, "k1", exp, now); err != nil || ev.ID == 0 || ev.AdminToken != "tok1" {
		t.Fatalf("create: %+v %v", ev, err)
	}
	if used, err := s.ConfirmationUsed(ctx, "k1"); err != nil || !used {
		t.Fatalf("used: %v %v", used, err)
	}

	// Deleted, then the same link again: refused, nothing created.
	if err := s.DeleteEvent(ctx, ev.ID); err != nil {
		t.Fatal(err)
	}
	again := model.Event{Title: "Fête", AdminEmail: "a@example.org", AdminToken: "tok1"}
	if err := s.CreateConfirmedEvent(ctx, &again, "k1", exp, now); !errors.Is(err, ErrConfirmationUsed) {
		t.Fatalf("second use: %v", err)
	}
	if evs, _ := s.ListEventSummaries(ctx); len(evs) != 0 {
		t.Fatalf("%d events after a second use", len(evs))
	}

	// Expired links are forgotten at the next creation.
	other := model.Event{Title: "Loto", AdminEmail: "b@example.org"}
	if err := s.CreateConfirmedEvent(ctx, &other, "k2", exp.Add(48*time.Hour), exp.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if used, _ := s.ConfirmationUsed(ctx, "k1"); used {
		t.Error("an expired link is still remembered")
	}
}
