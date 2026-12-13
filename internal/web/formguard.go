package web

import (
	"net/http"
	"time"
)

// The creation form is guarded against the bots that fill in every form
// they find: a hidden field that people never see (the honeypot, as on the
// sign-up forms), and a minimum time between showing the form and sending
// it. The time the form was shown travels in a sealed field, so a bot
// cannot change it.

const purposeForm = "form"

// minFillTime is the least time a person needs to fill in the form. Bots
// send it at once.
const minFillTime = 3 * time.Second

// formTTL is how long a form shown can still be sent.
const formTTL = 24 * time.Hour

// formStamp is what the sealed field holds.
type formStamp struct {
	Shown int64 `json:"s"` // Unix seconds
}

// formToken returns the sealed field of a form shown now.
func (s *Server) formToken() string {
	now := s.now()
	tok, err := s.seal.seal(purposeForm, formStamp{Shown: now.Unix()}, now.Add(formTTL))
	if err != nil {
		panic(err) // only crypto/rand can fail
	}
	return tok
}

// isHoneypot reports whether the hidden field, which people never see, was
// filled in.
func isHoneypot(r *http.Request) bool { return r.FormValue("website") != "" }

// checkFormTime checks that the form was shown, by this server, between
// minFillTime and formTTL ago.
func (s *Server) checkFormTime(r *http.Request) error {
	var st formStamp
	if err := s.seal.open(purposeForm, r.FormValue("form_token"), s.now(), &st); err != nil {
		return userError("Le formulaire a expiré. Vérifiez les champs et envoyez-le à nouveau.")
	}
	if s.now().Sub(time.Unix(st.Shown, 0)) < minFillTime {
		return userError("Le formulaire a été envoyé trop vite. Vérifiez les champs et envoyez-le à nouveau.")
	}
	return nil
}
