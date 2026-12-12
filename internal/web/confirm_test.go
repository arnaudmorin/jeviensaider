package web

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"jeviensaider/internal/store"
)

func eventCount(t *testing.T, e *env) int {
	t.Helper()
	evs, err := e.store.ListEventSummaries(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return len(evs)
}

// With e-mails, nothing is stored until the organiser clicks the link of
// the confirmation mail.
func TestCreationConfirmedByEmail(t *testing.T) {
	fm := &fakeMailer{}
	e := newEnv(t, Config{Mailer: fm, MailEnabled: true, BaseURL: "https://jeviensaider.example", Retention: store.Retention{DefaultDays: 60, MaxDays: 180}})
	c := e.client()
	expect(t, e.get(c, "/"), 200, "On y envoie un lien pour confirmer la création")

	form := url.Values{"title": {"Fête de l'école"}, "date": {"2026-06-20"}, "location": {"Cour"},
		"description": {"Rendez-vous au stand accueil."}, "admin_email": {"orga@example.org"}, "notify": {"1"}, "retention_days": {"90"}}
	r := e.requestEvent(c, form)
	expect(t, r, 200, "Vérifiez votre boîte mail", "orga@example.org", "dans les 24 heures")
	if n := eventCount(t, e); n != 0 {
		t.Fatalf("%d events before the click", n)
	}
	msgs := fm.take()
	if len(msgs) != 1 {
		t.Fatalf("%d mails", len(msgs))
	}
	m := msgs[0]
	link := confirmLinkRe.FindString(m.Body)
	if m.To != "orga@example.org" || m.Subject != "Confirmez la création de « Fête de l'école »" || link == "" ||
		!strings.Contains(m.Body, "https://jeviensaider.example"+link) || !strings.Contains(m.Body, "du samedi 20 juin 2026") {
		t.Fatalf("confirmation mail: %+v", m)
	}

	// The click creates the event, with every field of the form, and sends
	// its links.
	r = e.get(c, link)
	expect(t, r, http.StatusSeeOther)
	adminPath := r.location
	expect(t, e.get(c, adminPath), 200, "il vient de vous être envoyé à orga@example.org", "Rendez-vous au stand accueil.", `value="Cour"`, `value="90"`)
	ev, err := e.store.EventByAdminToken(t.Context(), strings.TrimPrefix(adminPath, "/a/"))
	if err != nil || ev.Title != "Fête de l'école" || ev.Date != "2026-06-20" || !ev.NotifySignups || ev.RetentionDays != 90 {
		t.Fatalf("event: %+v %v", ev, err)
	}
	if msgs := fm.take(); len(msgs) != 1 || !strings.Contains(msgs[0].Body, "https://jeviensaider.example"+adminPath) {
		t.Fatalf("links mail: %+v", msgs)
	}

	// A second click (or a mail scanner that opened the link first) lands on
	// the same event, without a second one or a second mail.
	r = e.get(e.client(), link)
	expect(t, r, http.StatusSeeOther)
	if r.location != adminPath || eventCount(t, e) != 1 || len(fm.take()) != 0 {
		t.Fatalf("second click: %q, %d events", r.location, eventCount(t, e))
	}

	// Forged or damaged links.
	expect(t, e.get(c, "/events/confirm/forged"), http.StatusNotFound, "pas valide")
	expect(t, e.get(c, link[:len(link)-2]+"AA"), http.StatusNotFound, "pas valide")
	if eventCount(t, e) != 1 {
		t.Fatal("a forged link created an event")
	}
}

func TestConfirmationExpires(t *testing.T) {
	fm := &fakeMailer{}
	e := newEnv(t, Config{Mailer: fm, MailEnabled: true, BaseURL: "https://jeviensaider.example"})
	c := e.client()
	expect(t, e.requestEvent(c, url.Values{"title": {"Fête"}, "admin_email": {"orga@example.org"}}), 200)
	link := e.takeConfirmLink()
	e.setClock(e.now().Add(confirmTTL + time.Minute))
	expect(t, e.get(c, link), http.StatusNotFound, "il a expiré", "Recommencez")
	if n := eventCount(t, e); n != 0 {
		t.Fatalf("%d events from an expired link", n)
	}
}

// Confirming does not use up the daily quota of mails to the address twice:
// the link was mailed there, so the address is verified.
func TestConfirmationQuota(t *testing.T) {
	fm := &fakeMailer{}
	e := newEnv(t, Config{Mailer: fm, MailEnabled: true, BaseURL: "https://x.example", MailLimits: &MailLimits{CreatedPerAddressPerDay: 2}})
	c := e.client()
	for i := range 2 {
		r := e.post(c, "/events", url.Values{"title": {"T"}, "admin_email": {"a@example.org"}})
		expect(t, r, http.StatusSeeOther)
		expect(t, e.get(c, r.location), 200, "il vient de vous être envoyé")
		if msgs := fm.take(); len(msgs) != 1 {
			t.Fatalf("event %d: %d links mails", i, len(msgs))
		}
	}
	expect(t, e.requestEvent(c, url.Values{"title": {"T"}, "admin_email": {"a@example.org"}}), http.StatusBadRequest, "Trop de demandes")
}

// The retention chosen in the form is capped by the server's maximum when
// the link is clicked.
func TestConfirmationRetentionCapped(t *testing.T) {
	fm := &fakeMailer{}
	cfg := Config{Mailer: fm, MailEnabled: true, BaseURL: "https://x.example", Retention: store.Retention{DefaultDays: 60, MaxDays: 180}}
	e := newEnv(t, cfg)
	c := e.client()
	expect(t, e.requestEvent(c, url.Values{"title": {"T"}, "admin_email": {"a@example.org"}, "retention_days": {"150"}}), 200)
	link := e.takeConfirmLink()

	// The same server key, restarted with a lower maximum.
	cfg.Retention = store.Retention{DefaultDays: 30, MaxDays: 60}
	e2 := newEnv(t, cfg)
	r := e2.get(c, link)
	expect(t, r, http.StatusSeeOther)
	ev, err := e2.store.EventByAdminToken(t.Context(), strings.TrimPrefix(r.location, "/a/"))
	if err != nil || ev.RetentionDays != 60 {
		t.Fatalf("retention: %+v %v", ev, err)
	}
}

// Without e-mails, there is no way to confirm: the event is created at once.
func TestCreationWithoutEmails(t *testing.T) {
	e := newEnv(t, Config{Mailer: &fakeMailer{}})
	c := e.client()
	r := e.requestEvent(c, url.Values{"title": {"T"}, "admin_email": {"a@example.org"}})
	expect(t, r, http.StatusSeeOther)
	if !strings.HasPrefix(r.location, "/a/") || eventCount(t, e) != 1 {
		t.Fatalf("not created at once: %q", r.location)
	}
}
