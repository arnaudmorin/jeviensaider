package web

import (
	"bytes"
	"image/jpeg"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"
)

// challengeForm returns the creation form with the anti-spam of a fresh home
// page, and the right answers.
func challengeForm(t *testing.T, e *env, c *http.Client) (url.Values, []challengeData) {
	t.Helper()
	form := e.solveChallenges(c, url.Values{"title": {"Fête"}, "admin_email": {"orga@example.org"}})
	var ds []challengeData
	for i := 1; i <= challengeCount; i++ {
		var d challengeData
		if err := e.seal.open(purposeCaptcha, form.Get("captcha_"+strconv.Itoa(i)), e.now(), &d); err != nil {
			t.Fatal(err)
		}
		ds = append(ds, d)
	}
	return form, ds
}

func TestChallengePage(t *testing.T) {
	e := newEnv(t, Config{})
	c := e.client()
	r := e.get(c, "/")
	expect(t, r, 200, "Anti-spam : de quel animal s'agit-il ?", `name="anti_1"`, `name="anti_2"`, `<option value="3">éléphant</option>`)
	if r.header.Get("Cache-Control") != "no-store" {
		t.Error("the home page can be cached with its challenges")
	}
	_, ds := challengeForm(t, e, c)
	if ds[0].Animal == ds[1].Animal {
		t.Error("the same animal twice")
	}

	// The photo is a JPEG whose bytes change on each request.
	form, _ := challengeForm(t, e, c)
	img := func() []byte {
		res, err := c.Get(e.ts.URL + "/captcha/" + form.Get("captcha_1"))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var b bytes.Buffer
		b.ReadFrom(res.Body)
		if res.StatusCode != 200 || res.Header.Get("Content-Type") != "image/jpeg" || res.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("image: %d %v", res.StatusCode, res.Header)
		}
		if _, err := jpeg.Decode(bytes.NewReader(b.Bytes())); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	same := 0
	a := img()
	for range 5 {
		if bytes.Equal(a, img()) {
			same++
		}
	}
	if same == 5 {
		t.Error("the photo has the same bytes on each request")
	}
	expect(t, e.get(c, "/captcha/forged"), http.StatusNotFound)
}

func TestChallengeAnswers(t *testing.T) {
	e := newEnv(t, Config{})
	c := e.client()
	count := func() int {
		evs, err := e.store.ListEventSummaries(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return len(evs)
	}

	// Missing, wrong, or a token from another field: refused, the form is
	// kept, with new photos.
	form, ds := challengeForm(t, e, c)
	form.Del("anti_2")
	r := e.post(c, "/events", form)
	expect(t, r, http.StatusBadRequest, "un des animaux n&#39;est pas le bon", `value="Fête"`, `value="orga@example.org"`)
	if challengeRe.FindStringSubmatch(r.body)[2] == form.Get("captcha_1") {
		t.Error("the same photos are shown again")
	}

	form, ds = challengeForm(t, e, c)
	form.Set("anti_1", strconv.Itoa(ds[1].Animal))
	expect(t, e.post(c, "/events", form), http.StatusBadRequest, "un des animaux")

	form, _ = challengeForm(t, e, c)
	form.Set("captcha_2", form.Get("captcha_1"))
	form.Set("anti_2", form.Get("anti_1"))
	expect(t, e.post(c, "/events", form), http.StatusBadRequest, "un des animaux")

	form, _ = challengeForm(t, e, c)
	form.Set("captcha_1", "forged")
	expect(t, e.post(c, "/events", form), http.StatusBadRequest, "un des animaux")
	if n := count(); n != 0 {
		t.Fatalf("%d events created with a wrong anti-spam", n)
	}

	// Right answers: created. Sent again (a bot replaying a solved form):
	// refused.
	form, _ = challengeForm(t, e, c)
	expect(t, e.post(c, "/events", form), http.StatusSeeOther)
	expect(t, e.post(c, "/events", form), http.StatusBadRequest, "un des animaux")

	// A wrong answer burns the photos too: no second guess.
	form, ds = challengeForm(t, e, c)
	right := form.Get("anti_1")
	form.Set("anti_1", strconv.Itoa(ds[1].Animal))
	e.post(c, "/events", form)
	form.Set("anti_1", right)
	expect(t, e.post(c, "/events", form), http.StatusBadRequest, "un des animaux")

	// Too late.
	form, _ = challengeForm(t, e, c)
	e.setClock(e.now().Add(challengeTTL + time.Minute))
	expect(t, e.post(c, "/events", form), http.StatusBadRequest, "un des animaux")
	if n := count(); n != 1 {
		t.Fatalf("%d events, want 1", n)
	}
}

// The password, if any, is still required on top of the anti-spam; a wrong
// password does not reveal whether the animals were right.
func TestChallengeAndPassword(t *testing.T) {
	e := newEnv(t, Config{CreatePassword: "secret"})
	c := e.client()
	form, _ := challengeForm(t, e, c)
	form.Set("password", "bad")
	expect(t, e.post(c, "/events", form), http.StatusBadRequest, "Mot de passe de création incorrect")
	form, _ = challengeForm(t, e, c)
	form.Set("password", "secret")
	expect(t, e.post(c, "/events", form), http.StatusSeeOther)
}

func TestNonceSetBounded(t *testing.T) {
	n := newNonceSet()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	if !n.use("a", now, now.Add(time.Minute)) || n.use("a", now, now.Add(time.Minute)) {
		t.Fatal("a nonce is used once")
	}
	for i := range maxNonces {
		n.use(strconv.Itoa(i), now, now.Add(time.Minute))
	}
	if n.use("full", now, now.Add(time.Minute)) {
		t.Error("accepted past the bound")
	}
	later := now.Add(2 * time.Minute)
	if !n.use("full", later, later.Add(time.Minute)) || len(n.seen) != 1 {
		t.Errorf("expired nonces not reclaimed: %d left", len(n.seen))
	}
}
