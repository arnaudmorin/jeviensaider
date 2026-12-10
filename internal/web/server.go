// Package web serves the HTML interface: public sign-up pages and the
// secret-link admin pages.
package web

import (
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"jeviensaider/internal/store"
)

// Config tunes the server.
type Config struct {
	// BaseURL is the public origin (e.g. "https://jeviensaider.example.org"),
	// used to display shareable links. Empty: derived from each request.
	BaseURL string
	// CreatePassword, if set, is required to create a new event.
	CreatePassword string
	// Key is the server's secret key (KeySize bytes): it seals the anti-spam
	// challenges and the links that confirm an event's creation. Keep it
	// across restarts, or pending links stop working. Nil: a random key.
	Key []byte
	// TrustProxy makes the server honour X-Forwarded-For / X-Forwarded-Proto.
	TrustProxy bool
	// PostsPerMinute is the per-IP rate limit on POST requests (0: default 60).
	PostsPerMinute int
	// Retention is how long events are kept after their last day of activity
	// (the zero value: kept forever), and how long an organiser can choose.
	// The deletion itself is run by the caller with store.Cleanup.
	Retention store.Retention
	// Mailer queues e-mails to organisers (nil: none are sent). MailEnabled
	// says whether they really leave the server (an SMTP server is set up).
	Mailer      Mailer
	MailEnabled bool
	// MailLimits caps outgoing mails (nil: DefaultMailLimits).
	MailLimits *MailLimits
	// Now is the clock, for date checks and e-mail limits (nil: time.Now).
	// Tests set a fixed one.
	Now    func() time.Time
	Logger *slog.Logger
}

// Server holds the dependencies of the HTTP handlers.
type Server struct {
	store   *store.Store
	cfg     Config
	log     *slog.Logger
	limiter *limiter
	mails   *mailBudget
	now     func() time.Time
	seal    *sealer
	// usedNonces holds the anti-spam challenges already answered.
	usedNonces *nonceSet
}

// New builds a Server.
func New(st *store.Store, cfg Config) (*Server, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.PostsPerMinute <= 0 {
		cfg.PostsPerMinute = 60
	}
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	s := &Server{store: st, cfg: cfg, log: cfg.Logger, limiter: newLimiter(cfg.PostsPerMinute)}
	limits := DefaultMailLimits()
	if cfg.MailLimits != nil {
		limits = *cfg.MailLimits
	}
	s.mails = newMailBudget(limits)
	s.now = cfg.Now
	if s.now == nil {
		s.now = time.Now
	}
	key := cfg.Key
	if key == nil {
		key = make([]byte, KeySize)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
	}
	var err error
	if s.seal, err = newSealer(key); err != nil {
		return nil, err
	}
	s.usedNonces = newNonceSet()
	if _, err := captchaPhotos(); err != nil {
		return nil, err
	}
	return s, nil
}

// Handler returns the full HTTP handler with middleware.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /{$}", s.home)
	mux.HandleFunc("POST /events", s.createEvent)
	mux.HandleFunc("GET /events/confirm/{token}", s.confirmEvent)
	mux.HandleFunc("GET /captcha/{token}", s.captchaImage)
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.Handle("GET /static/", s.staticHandler())

	// Public, per event.
	mux.HandleFunc("GET /e/{slug}", s.withEvent(s.eventPage))
	mux.HandleFunc("GET /e/{slug}/slots/{id}/signup", s.withEvent(s.signupForm))
	mux.HandleFunc("POST /e/{slug}/slots/{id}/signup", s.withEvent(s.signupSubmit))
	mux.HandleFunc("GET /e/{slug}/lists/{id}/signup", s.withEvent(s.pledgeForm))
	mux.HandleFunc("POST /e/{slug}/lists/{id}/signup", s.withEvent(s.pledgeSubmit))
	mux.HandleFunc("GET /e/{slug}/stands/{id}", s.withEvent(s.standInfo))
	mux.HandleFunc("POST /e/{slug}/forget", s.withEvent(s.forget))
	mux.HandleFunc("GET /e/{slug}/me/{token}", s.withVolunteer(s.mePage))
	mux.HandleFunc("POST /e/{slug}/me/{token}", s.withVolunteer(s.meUpdate))
	mux.HandleFunc("POST /e/{slug}/me/{token}/signups/{id}/delete", s.withVolunteer(s.meCancel))
	mux.HandleFunc("POST /e/{slug}/me/{token}/pledges/{id}/delete", s.withVolunteer(s.mePledgeCancel))
	mux.HandleFunc("POST /e/{slug}/me/{token}/renew", s.withVolunteer(s.meRenew))
	mux.HandleFunc("GET /e/{slug}/me/{token}/agenda.ics", s.withVolunteer(s.meCalendar))

	// Admin, the token is the credential.
	mux.HandleFunc("GET /a/{token}", s.withAdmin(s.adminPage))
	mux.HandleFunc("POST /a/{token}/event", s.withAdmin(s.adminUpdateEvent))
	mux.HandleFunc("POST /a/{token}/status", s.withAdmin(s.adminSetStatus))
	mux.HandleFunc("POST /a/{token}/stands", s.withAdmin(s.adminCreateStand))
	mux.HandleFunc("POST /a/{token}/stands/{id}", s.withAdmin(s.adminUpdateStand))
	mux.HandleFunc("POST /a/{token}/stands/{id}/delete", s.withAdmin(s.adminDeleteStand))
	mux.HandleFunc("POST /a/{token}/stands/{id}/move", s.withAdmin(s.adminMoveStand))
	mux.HandleFunc("POST /a/{token}/stands/order", s.withAdmin(s.adminOrderStands))
	mux.HandleFunc("POST /a/{token}/stands/{id}/slots", s.withAdmin(s.adminGenerateSlots))
	mux.HandleFunc("POST /a/{token}/slots/{id}", s.withAdmin(s.adminUpdateSlot))
	mux.HandleFunc("POST /a/{token}/slots/{id}/delete", s.withAdmin(s.adminDeleteSlot))
	mux.HandleFunc("POST /a/{token}/moments", s.withAdmin(s.adminCreateMoment))
	mux.HandleFunc("POST /a/{token}/moments/{id}", s.withAdmin(s.adminUpdateMoment))
	mux.HandleFunc("POST /a/{token}/moments/{id}/delete", s.withAdmin(s.adminDeleteMoment))
	mux.HandleFunc("POST /a/{token}/signups", s.withAdmin(s.adminAddSignup))
	mux.HandleFunc("POST /a/{token}/signups/{id}/delete", s.withAdmin(s.adminDeleteSignup))
	mux.HandleFunc("POST /a/{token}/lists", s.withAdmin(s.adminCreateList))
	mux.HandleFunc("POST /a/{token}/lists/{id}", s.withAdmin(s.adminUpdateList))
	mux.HandleFunc("POST /a/{token}/lists/{id}/delete", s.withAdmin(s.adminDeleteList))
	mux.HandleFunc("POST /a/{token}/pledges", s.withAdmin(s.adminAddPledge))
	mux.HandleFunc("POST /a/{token}/pledges/{id}/delete", s.withAdmin(s.adminDeletePledge))
	mux.HandleFunc("GET /a/{token}/export.csv", s.withAdmin(s.adminExportCSV))
	mux.HandleFunc("GET /a/{token}/planning.pdf", s.withAdmin(s.adminPDF))
	mux.HandleFunc("POST /a/{token}/purge", s.withAdmin(s.adminPurge))
	mux.HandleFunc("POST /a/{token}/duplicate", s.withAdmin(s.adminDuplicate))
	mux.HandleFunc("POST /a/{token}/resend", s.withAdmin(s.adminResendLinks))
	mux.HandleFunc("POST /a/{token}/delete", s.withAdmin(s.adminDeleteEvent))

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.renderError(w, r, http.StatusNotFound, "Cette page n'existe pas.")
	})

	var h http.Handler = mux
	h = s.rateLimit(h)
	h = s.csrf(h)
	h = s.limitBody(h)
	h = s.securityHeaders(h)
	h = s.logRequests(h)
	h = s.recoverPanics(h)
	return h
}

func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Ping(r.Context()); err != nil {
		s.log.Error("healthz", "err", err)
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Write([]byte("ok\n"))
}

// redirect sends a 303 See Other (POST/redirect/GET).
func redirect(w http.ResponseWriter, r *http.Request, url string) {
	http.Redirect(w, r, url, http.StatusSeeOther)
}

// serverError logs err and renders a generic error page.
func (s *Server) serverError(w http.ResponseWriter, r *http.Request, err error) {
	s.log.Error("internal error", "path", redactPath(r.URL.Path), "err", err)
	s.renderError(w, r, http.StatusInternalServerError, "Une erreur inattendue s'est produite. Réessayez dans un instant.")
}

// storeError maps store errors to HTTP responses; returns true if handled.
func (s *Server) storeError(w http.ResponseWriter, r *http.Request, err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, store.ErrNotFound) {
		s.renderError(w, r, http.StatusNotFound, "Élément introuvable (il a peut-être été supprimé).")
		return true
	}
	s.serverError(w, r, err)
	return true
}
