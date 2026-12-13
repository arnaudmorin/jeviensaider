package web

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

var (
	createdPerRecipientPerDay = DefaultMailLimits().CreatedPerAddressPerDay
	createdPerHour            = DefaultMailLimits().CreatedPerHour
	signupMailsPerEventHour   = DefaultMailLimits().SignupsPerEventPerHour
)

// The limits of "created" mails apply to the confirmation mails: they are
// the ones sent to an address that a visitor typed.
func TestCreationMailLimits(t *testing.T) {
	fm := &fakeMailer{}
	e := newEnv(t, Config{Mailer: fm, MailEnabled: true, BaseURL: "https://jeviensaider.example", TrustProxy: true})
	c := e.client()
	for i := 0; i < createdPerRecipientPerDay+2; i++ {
		r := e.requestEvent(c, url.Values{"title": {"Spam"}, "admin_email": {"Victim@example.org"}})
		if i < createdPerRecipientPerDay {
			expect(t, r, http.StatusOK, "Vérifiez votre boîte mail")
		} else {
			expect(t, r, http.StatusBadRequest, "Trop de demandes", `value="Spam"`)
		}
	}
	if n := len(fm.take()); n != createdPerRecipientPerDay {
		t.Errorf("%d mails to one address, want %d", n, createdPerRecipientPerDay)
	}

	// The hourly cap over all addresses, from many clients.
	for i := 0; i < createdPerHour+5; i++ {
		e.requestEventFrom(c, fmt.Sprintf("192.0.2.%d", i+1), url.Values{"title": {"Spam"}, "admin_email": {"v" + strings.Repeat("x", i) + "@example.org"}})
	}
	if n := len(fm.take()); n != createdPerHour-createdPerRecipientPerDay {
		t.Errorf("%d confirmation mails in the hour, want %d", n, createdPerHour-createdPerRecipientPerDay)
	}
	if evs, _ := e.store.ListEventSummaries(t.Context()); len(evs) != 0 {
		t.Errorf("%d events created without a click on the link", len(evs))
	}
}

func TestSignupMailsPause(t *testing.T) {
	fm := &fakeMailer{}
	e := newEnv(t, Config{Mailer: fm, MailEnabled: true, BaseURL: "https://jeviensaider.example"})
	admin := e.client()
	adminPath, pub, slot := openEventWithSlot(t, e, admin, url.Values{"title": {"Fête"}, "admin_email": {"orga@example.org"}, "notify": {"1"}})
	fm.take()

	// Sign up and cancel in a loop.
	v := e.client()
	r := e.post(v, pub+"/slots/"+slot+"/signup", url.Values{"name": {"Spammer"}})
	me := strings.TrimSuffix(r.location, "?welcome=1")
	for i := 0; i < signupMailsPerEventHour; i++ {
		id := regexp.MustCompile(`/signups/(\d+)/delete`).FindStringSubmatch(e.get(v, me).body)[1]
		e.post(v, me+"/signups/"+id+"/delete", nil)
		e.post(v, pub+"/slots/"+slot+"/signup", url.Values{"name": {"Spammer"}})
	}
	msgs := fm.take()
	if len(msgs) != signupMailsPerEventHour+1 {
		t.Fatalf("%d mails, want %d and one pause notice", len(msgs), signupMailsPerEventHour)
	}
	last := msgs[len(msgs)-1]
	if !strings.Contains(last.Subject, "notifications en pause") || !strings.Contains(last.Body, "jusqu'à") || !strings.Contains(last.Body, adminPath) {
		t.Errorf("pause mail: %+v", last)
	}

	// An hour later, notifications resume.
	e.setClock(time.Date(2026, 5, 1, 13, 0, 1, 0, time.UTC))
	e.post(e.client(), pub+"/slots/"+slot+"/signup", url.Values{"name": {"Paul"}})
	if msgs := fm.take(); len(msgs) != 1 || !strings.HasPrefix(msgs[0].Subject, "Inscription : Paul") {
		t.Errorf("after an hour: %+v", msgs)
	}
}

func TestWindowCounterBounded(t *testing.T) {
	c := newWindowCounter(time.Hour)
	t0 := time.Now()
	for i := 0; i < maxCounterKeys; i++ {
		c.hit(strings.Repeat("k", 1)+string(rune(i+1000)), t0)
	}
	if n, _ := c.hit("new", t0); n != 0 {
		t.Error("counter grew past its bound")
	}
	if n, _ := c.hit("new", t0.Add(time.Hour)); n != 1 {
		t.Error("expired keys not reclaimed")
	}
}

func TestMailLimitsConfigurable(t *testing.T) {
	// Custom limits.
	fm := &fakeMailer{}
	e := newEnv(t, Config{Mailer: fm, MailEnabled: true, BaseURL: "https://x.example", MailLimits: &MailLimits{CreatedPerAddressPerDay: 1, PerHour: 2}})
	c := e.client()
	for _, to := range []string{"a@example.org", "a@example.org", "b@example.org", "c@example.org"} {
		e.requestEvent(c, url.Values{"title": {"T"}, "admin_email": {to}})
	}
	if msgs := fm.take(); len(msgs) != 2 || msgs[0].To != "a@example.org" || msgs[1].To != "b@example.org" {
		t.Errorf("custom limits: %+v", msgs)
	}

	// No limits at all.
	fm = &fakeMailer{}
	e = newEnv(t, Config{Mailer: fm, MailEnabled: true, BaseURL: "https://x.example", MailLimits: &MailLimits{}})
	c = e.client()
	for i := 0; i < 50; i++ {
		e.requestEvent(c, url.Values{"title": {"T"}, "admin_email": {"a@example.org"}})
	}
	if n := len(fm.take()); n != 50 {
		t.Errorf("unlimited: %d mails, want 50", n)
	}
}

// One client cannot use up the hourly limit of the whole site: confirmation
// mails are limited per IP address first, and the refused ones do not count
// in the other limits.
func TestConfirmationMailsPerIP(t *testing.T) {
	fm := &fakeMailer{}
	e := newEnv(t, Config{Mailer: fm, MailEnabled: true, BaseURL: "https://x.example", TrustProxy: true,
		MailLimits: &MailLimits{CreatedPerIPPerHour: 2, CreatedPerHour: 5}})
	c := e.client()
	form := func(i int) url.Values {
		return url.Values{"title": {"T"}, "admin_email": {fmt.Sprintf("a%d@example.org", i)}}
	}
	for i := range 2 {
		expect(t, e.requestEventFrom(c, "198.51.100.7", form(i)), 200, "Vérifiez votre boîte mail")
	}
	for i := range 5 {
		expect(t, e.requestEventFrom(c, "198.51.100.7", form(10+i)), http.StatusBadRequest, "depuis votre connexion", `value="T"`)
	}
	// IPv6: one /64 is one client.
	expect(t, e.requestEventFrom(c, "2001:db8:1:2::1", form(20)), 200)
	expect(t, e.requestEventFrom(c, "2001:db8:1:2:ffff::9", form(21)), 200)
	expect(t, e.requestEventFrom(c, "2001:db8:1:2::1", form(22)), http.StatusBadRequest, "depuis votre connexion")
	// The refused requests did not use up the site's limit: one mail left.
	expect(t, e.requestEventFrom(c, "203.0.113.5", form(30)), 200)
	expect(t, e.requestEventFrom(c, "203.0.113.6", form(31)), http.StatusBadRequest, "en ce moment sur le site")
	if n := len(fm.take()); n != 5 {
		t.Errorf("%d confirmation mails, want 5", n)
	}

	// An hour later, the client can ask again.
	e.setClock(e.now().Add(time.Hour))
	expect(t, e.requestEventFrom(c, "198.51.100.7", form(40)), 200)
}
