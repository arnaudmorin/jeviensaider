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

// With e-mails, nothing is stored until the organiser opens the link of the
// confirmation mail and presses the button of its page.
func TestCreationConfirmedByEmail(t *testing.T) {
	fm := &fakeMailer{}
	e := newEnv(t, Config{Mailer: fm, MailEnabled: true, BaseURL: "https://jeviensaider.example", Retention: store.Retention{DefaultDays: 60, MaxDays: 180}})
	c := e.client()
	expect(t, e.get(c, "/"), 200, "On y envoie un lien pour confirmer la création")

	form := url.Values{"title": {"Fête de l'école http://spam.example"}, "date": {"2026-06-20"}, "location": {"Cour"},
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
	if m.To != "orga@example.org" || m.Subject != "Confirmez la création de votre événement" || link == "" ||
		!strings.Contains(m.Body, "https://jeviensaider.example"+link) {
		t.Fatalf("confirmation mail: %+v", m)
	}
	// Nothing typed in the form is in the mail: a bot cannot use it to send
	// its own text to someone.
	for _, typed := range []string{"Fête", "spam.example", "Cour", "Rendez-vous", "juin"} {
		if strings.Contains(m.Subject+m.Body, typed) {
			t.Errorf("the confirmation mail contains %q", typed)
		}
	}

	// Opening the link (as a mail scanner does) shows the event and a
	// button, and creates nothing.
	for range 2 {
		expect(t, e.get(e.client(), link), 200, "Fête de l&#39;école http://spam.example", "samedi 20 juin 2026", "Cour", "orga@example.org",
			`<form method="post" action="`+link+`">`)
	}
	if n := eventCount(t, e); n != 0 || len(fm.take()) != 0 {
		t.Fatalf("%d events after opening the link", n)
	}

	// The button creates the event, with every field of the form, and sends
	// its links.
	r = e.post(c, link, url.Values{})
	expect(t, r, http.StatusSeeOther)
	adminPath := r.location
	expect(t, e.get(c, adminPath), 200, "il vient de vous être envoyé à orga@example.org", "Rendez-vous au stand accueil.", `value="Cour"`, `value="90"`)
	ev, err := e.store.EventByAdminToken(t.Context(), strings.TrimPrefix(adminPath, "/a/"))
	if err != nil || ev.Title != "Fête de l'école http://spam.example" || ev.Date != "2026-06-20" || !ev.NotifySignups || ev.RetentionDays != 90 {
		t.Fatalf("event: %+v %v", ev, err)
	}
	if msgs := fm.take(); len(msgs) != 1 || !strings.Contains(msgs[0].Body, "https://jeviensaider.example"+adminPath) {
		t.Fatalf("links mail: %+v", msgs)
	}

	// Opening the link or pressing the button again lands on the same
	// event, without a second one or a second mail.
	for _, r := range []resp{e.get(e.client(), link), e.post(e.client(), link, url.Values{})} {
		expect(t, r, http.StatusSeeOther)
		if r.location != adminPath {
			t.Fatalf("again: %q", r.location)
		}
	}
	if n := eventCount(t, e); n != 1 || len(fm.take()) != 0 {
		t.Fatalf("again: %d events", n)
	}

	// Once the event is deleted, the link does not bring it back.
	expect(t, e.post(c, adminPath+"/delete", url.Values{"confirm": {"yes"}}), http.StatusSeeOther)
	expect(t, e.get(c, link), http.StatusGone, "déjà servi")
	expect(t, e.post(c, link, url.Values{}), http.StatusGone, "déjà servi")
	if n := eventCount(t, e); n != 0 {
		t.Fatalf("a deleted event came back: %d events", n)
	}

	// Forged or damaged links.
	expect(t, e.get(c, "/events/confirm/forged"), http.StatusNotFound, "pas valide")
	expect(t, e.post(c, "/events/confirm/forged", url.Values{}), http.StatusNotFound, "pas valide")
	expect(t, e.get(c, link[:len(link)-2]+"AA"), http.StatusNotFound, "pas valide")
}

func TestConfirmationExpires(t *testing.T) {
	fm := &fakeMailer{}
	e := newEnv(t, Config{Mailer: fm, MailEnabled: true, BaseURL: "https://jeviensaider.example"})
	c := e.client()
	expect(t, e.requestEvent(c, url.Values{"title": {"Fête"}, "admin_email": {"orga@example.org"}}), 200)
	link := e.takeConfirmLink()
	e.setClock(e.now().Add(confirmTTL + time.Minute))
	expect(t, e.get(c, link), http.StatusNotFound, "il a expiré", "Recommencez")
	expect(t, e.post(c, link, url.Values{}), http.StatusNotFound, "il a expiré")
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
	expect(t, e.requestEvent(c, url.Values{"title": {"T"}, "admin_email": {"a@example.org"}}), http.StatusBadRequest, "aujourd&#39;hui avec cette adresse")

	// The limit of the whole site is not blamed on the address.
	e = newEnv(t, Config{Mailer: fm, MailEnabled: true, BaseURL: "https://x.example", MailLimits: &MailLimits{CreatedPerHour: 1}})
	expect(t, e.requestEvent(c, url.Values{"title": {"T"}, "admin_email": {"a@example.org"}}), 200)
	expect(t, e.requestEvent(c, url.Values{"title": {"T"}, "admin_email": {"b@example.org"}}), http.StatusBadRequest, "en ce moment sur le site")
}

// The retention chosen in the form is capped by the server's maximum when
// the button is pressed.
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
	r := e2.post(c, link, url.Values{})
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
