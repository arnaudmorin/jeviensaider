package web

import (
	"net/http"
	"net/url"
	"regexp"
	"testing"
	"time"
)

var formTokenRe = regexp.MustCompile(`name="form_token" value="([^"]+)"`)

// The form of a fresh home page, filled in.
func shownForm(t *testing.T, e *env, c *http.Client) url.Values {
	t.Helper()
	r := e.get(c, "/")
	expect(t, r, 200, `name="website"`, `class="hp"`)
	if r.header.Get("Cache-Control") != "no-store" {
		t.Error("the home page can be cached with its form token")
	}
	m := formTokenRe.FindStringSubmatch(r.body)
	if m == nil {
		t.Fatal("no form token")
	}
	return url.Values{"title": {"Fête"}, "admin_email": {"orga@example.org"}, "form_token": {m[1]}}
}

func TestFormGuard(t *testing.T) {
	e := newEnv(t, Config{})
	c := e.client()

	// Sent at once, as bots do: refused, the form is kept, with a new token.
	form := shownForm(t, e, c)
	r := e.post(c, "/events", form)
	expect(t, r, http.StatusBadRequest, "envoyé trop vite", `value="Fête"`, `value="orga@example.org"`)
	if m := formTokenRe.FindStringSubmatch(r.body); m == nil || m[1] == form.Get("form_token") {
		t.Fatal("the form shown again has no new token")
	}

	// A person sends it a few seconds later: created.
	e.setClock(e.now().Add(minFillTime))
	expect(t, e.post(c, "/events", form), http.StatusSeeOther)

	// No token, a forged one, or one from yesterday: refused.
	for _, tok := range []string{"", "forged"} {
		f := shownForm(t, e, c)
		f.Set("form_token", tok)
		expect(t, e.post(c, "/events", f), http.StatusBadRequest, "Le formulaire a expiré")
	}
	form = shownForm(t, e, c)
	e.setClock(e.now().Add(formTTL + time.Minute))
	expect(t, e.post(c, "/events", form), http.StatusBadRequest, "Le formulaire a expiré")
	if n := eventCount(t, e); n != 1 {
		t.Fatalf("%d events, want 1", n)
	}
}

// A bot fills in the field that people never see: it is told that all
// went well, and nothing happens.
func TestFormHoneypot(t *testing.T) {
	fm := &fakeMailer{}
	e := newEnv(t, Config{Mailer: fm, MailEnabled: true, BaseURL: "https://x.example"})
	c := e.client()
	expect(t, e.requestEvent(c, url.Values{"title": {"Buy now"}, "admin_email": {"victim@example.org"}, "website": {"http://spam.example"}}),
		200, "Vérifiez votre boîte mail")
	if n := len(fm.take()); n != 0 {
		t.Fatalf("%d mails sent for a bot", n)
	}

	e = newEnv(t, Config{})
	r := e.requestEvent(c, url.Values{"title": {"Buy now"}, "admin_email": {"victim@example.org"}, "website": {"x"}})
	expect(t, r, http.StatusSeeOther)
	if r.location != "/" || eventCount(t, e) != 0 {
		t.Fatalf("created for a bot: %q", r.location)
	}
}

// The password, if any, is still required on top of the guard.
func TestFormGuardAndPassword(t *testing.T) {
	e := newEnv(t, Config{CreatePassword: "secret"})
	c := e.client()
	expect(t, e.post(c, "/events", url.Values{"title": {"T"}, "admin_email": {"a@example.org"}, "password": {"bad"}}), http.StatusBadRequest, "Mot de passe de création incorrect")
	expect(t, e.post(c, "/events", url.Values{"title": {"T"}, "admin_email": {"a@example.org"}, "password": {"secret"}}), http.StatusSeeOther)
}
