package web

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"jeviensaider/internal/model"
	"jeviensaider/internal/store"
)

// ---- home / event creation ----

type homePage struct {
	Common
	NeedPassword bool
	MailEnabled  bool
	Error        string
	Form         model.Event
	Retention    retentionField
	FormToken    string // sealed time the form was shown
}

func (s *Server) homePage(c Common, form model.Event, errMsg string) homePage {
	return homePage{
		Common:       c,
		NeedPassword: s.cfg.CreatePassword != "",
		MailEnabled:  s.cfg.MailEnabled,
		Error:        errMsg,
		Form:         form,
		Retention:    s.retentionField(form.RetentionDays),
		FormToken:    s.formToken(),
	}
}

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	// The form holds the time it was shown: never cache the page.
	w.Header().Set("Cache-Control", "no-store")
	s.render(w, r, http.StatusOK, homeView(s.homePage(s.common(w, r, "Je viens aider"), model.Event{NotifySignups: true}, "")))
}

// createEvent checks the creation form. With e-mails enabled, nothing is
// stored yet: the organiser gets a link to a page whose button creates the
// event, which proves that the address is theirs. Without e-mails, the
// event is created at once.
func (s *Server) createEvent(w http.ResponseWriter, r *http.Request) {
	// A bot filled in the field that people never see: pretend that all
	// went well, so that it learns nothing, and do nothing.
	if isHoneypot(r) {
		s.log.Info("creation form: honeypot filled in")
		if s.cfg.MailEnabled {
			s.render(w, r, http.StatusOK, confirmSentView(confirmSentPage{
				Common: Common{Title: "Vérifiez votre boîte mail"}, Email: clean(r.FormValue("admin_email"), maxEmail, false), Hours: int(confirmTTL / time.Hour),
			}))
		} else {
			redirect(w, r, "/")
		}
		return
	}
	// An empty retention field gives the server default (stored as 0).
	ev, err := s.readEventForm(r)
	if !s.createPasswordOK(r) {
		err = userError("Mot de passe de création incorrect.")
	}
	if terr := s.checkFormTime(r); terr != nil && err == nil {
		err = terr
	}
	fail := func(err error) {
		w.Header().Set("Cache-Control", "no-store")
		s.render(w, r, http.StatusBadRequest, homeView(s.homePage(Common{Title: "Je viens aider"}, ev, err.Error())))
	}
	if err != nil {
		fail(err)
		return
	}
	if !s.cfg.MailEnabled {
		if err := s.store.CreateEvent(r.Context(), &ev); err != nil {
			s.serverError(w, r, err)
			return
		}
		s.createdRedirect(w, r, &ev, s.sendLinks(r, &ev, false))
		return
	}
	p := pendingFrom(ev)
	tok, err := s.seal.seal(purposeConfirm, p, s.now().Add(confirmTTL))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	switch why := s.sendConfirmation(r, p, tok); why {
	case "":
	case whyAddress:
		fail(userError("Trop de demandes de création aujourd'hui avec cette adresse. Réessayez demain."))
		return
	case whyIP:
		s.log.Warn("confirmation mail not sent: "+why, "ip", s.clientIP(r))
		fail(userError("Trop de demandes de création depuis votre connexion. Réessayez dans une heure."))
		return
	default:
		s.log.Warn("confirmation mail not sent: "+why, "to", p.AdminEmail)
		fail(userError("Trop de créations d'événements en ce moment sur le site. Réessayez dans une heure."))
		return
	}
	s.render(w, r, http.StatusOK, confirmSentView(confirmSentPage{
		Common: Common{Title: "Vérifiez votre boîte mail"}, Email: p.AdminEmail, Hours: int(confirmTTL / time.Hour),
	}))
}

// createdRedirect sends the organiser to the admin page of their new event.
func (s *Server) createdRedirect(w http.ResponseWriter, r *http.Request, ev *model.Event, sent bool) {
	msg := "Événement créé ! Ce lien d'administration est votre seule clé pour le gérer : ajoutez-le à vos favoris et ne le partagez qu'avec les organisateurs."
	if s.cfg.MailEnabled && sent {
		msg = "Événement créé ! Ce lien d'administration est votre seule clé pour le gérer : il vient de vous être envoyé à " + ev.AdminEmail + ". Ne le partagez qu'avec les organisateurs."
	}
	setFlash(w, "success", msg)
	redirect(w, r, adminURL(ev))
}

// ---- e-mail confirmation ----

const purposeConfirm = "confirm"

// confirmTTL is how long a confirmation link works.
const confirmTTL = 24 * time.Hour

func confirmURL(token string) string { return "/events/confirm/" + token }

type confirmSentPage struct {
	Common
	Email string
	Hours int
}

type confirmPage struct {
	Common
	Event  model.Event
	Action string
}

// pendingEvent is an event waiting for its confirmation. It lives only in
// the confirmation link, sealed: nothing is stored before the click on the
// button of that link's page.
type pendingEvent struct {
	Title         string `json:"t"`
	Date          string `json:"d,omitempty"`
	Location      string `json:"l,omitempty"`
	Description   string `json:"s,omitempty"`
	AdminEmail    string `json:"e"`
	NotifySignups bool   `json:"n,omitempty"`
	RetentionDays int    `json:"r,omitempty"`
	// Nonce makes the admin token and the key of the link in the store:
	// each link creates at most one event, once.
	Nonce string `json:"x"`
}

func pendingFrom(ev model.Event) pendingEvent {
	return pendingEvent{
		Title: ev.Title, Date: ev.Date, Location: ev.Location, Description: ev.Description,
		AdminEmail: ev.AdminEmail, NotifySignups: ev.NotifySignups, RetentionDays: ev.RetentionDays,
		Nonce: randomID(16),
	}
}

func (p pendingEvent) event() model.Event {
	return model.Event{
		Title: p.Title, Date: p.Date, Location: p.Location, Description: p.Description,
		AdminEmail: p.AdminEmail, NotifySignups: p.NotifySignups, RetentionDays: p.RetentionDays,
	}
}

// openConfirmation reads the pending event of a confirmation link. If the
// link is not valid, or it already created an event, it answers the request
// itself and returns false.
func (s *Server) openConfirmation(w http.ResponseWriter, r *http.Request) (p pendingEvent, adminToken string, ok bool) {
	w.Header().Set("Cache-Control", "no-store")
	if err := s.seal.open(purposeConfirm, r.PathValue("token"), s.now(), &p); err != nil || p.Nonce == "" {
		s.renderError(w, r, http.StatusNotFound,
			"Ce lien de confirmation n'est pas valide, ou il a expiré (il fonctionne "+strconv.Itoa(int(confirmTTL/time.Hour))+" heures). Recommencez la création de l'événement depuis la page d'accueil.")
		return p, "", false
	}
	adminToken = s.seal.derive("admin:" + p.Nonce)
	if s.redirectToCreated(w, r, adminToken) {
		return p, "", false
	}
	used, err := s.store.ConfirmationUsed(r.Context(), s.confirmKey(p))
	if err != nil {
		s.serverError(w, r, err)
		return p, "", false
	}
	if used {
		s.renderUsedLink(w, r)
		return p, "", false
	}
	return p, adminToken, true
}

// confirmKey identifies a confirmation link in the store. It is not the
// admin token, so the store does not keep the admin tokens of deleted events.
func (s *Server) confirmKey(p pendingEvent) string { return s.seal.derive("confirm:" + p.Nonce) }

// redirectToCreated sends to the admin page of the event that a link
// already created, if it still exists, and reports whether it did. Whoever
// holds the confirmation link was sent the admin link too.
func (s *Server) redirectToCreated(w http.ResponseWriter, r *http.Request, adminToken string) bool {
	ev, err := s.store.EventByAdminToken(r.Context(), adminToken)
	if err == nil {
		redirect(w, r, adminURL(ev))
		return true
	}
	if !errors.Is(err, store.ErrNotFound) {
		s.serverError(w, r, err)
		return true
	}
	return false
}

func (s *Server) renderUsedLink(w http.ResponseWriter, r *http.Request) {
	s.renderError(w, r, http.StatusGone, "Ce lien a déjà servi à créer un événement, qui a été supprimé depuis. Pour en créer un autre, recommencez depuis la page d'accueil.")
}

// confirmPage shows the event of a confirmation link, with the button that
// creates it. Opening the link creates nothing: mail scanners open links.
func (s *Server) confirmPage(w http.ResponseWriter, r *http.Request) {
	p, _, ok := s.openConfirmation(w, r)
	if !ok {
		return
	}
	s.render(w, r, http.StatusOK, confirmView(confirmPage{
		Common: Common{Title: "Créer l'événement"}, Event: p.event(), Action: confirmURL(r.PathValue("token")),
	}))
}

// confirmEvent creates the event of a confirmation link. Pressing the
// button again lands on the same event; after the event is deleted, the
// link creates nothing.
func (s *Server) confirmEvent(w http.ResponseWriter, r *http.Request) {
	p, adminToken, ok := s.openConfirmation(w, r)
	if !ok {
		return
	}
	ev := p.event()
	ev.AdminToken = adminToken
	// The server may have restarted with other settings since the link was
	// sent. The date was checked then, which is enough a day later.
	if s.cfg.Retention.Enabled() {
		ev.RetentionDays = min(ev.RetentionDays, s.cfg.Retention.Max())
	} else {
		ev.RetentionDays = 0
	}
	// The link expires at most confirmTTL from now: the store forgets it then.
	err := s.store.CreateConfirmedEvent(r.Context(), &ev, s.confirmKey(p), s.now().Add(confirmTTL), s.now())
	if errors.Is(err, store.ErrConfirmationUsed) {
		// Two clicks at once: the other one created it.
		if !s.redirectToCreated(w, r, adminToken) {
			s.renderUsedLink(w, r)
		}
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	s.createdRedirect(w, r, &ev, s.sendLinksConfirmed(r, &ev))
}

// createPasswordOK checks the creation password, if one is configured.
func (s *Server) createPasswordOK(r *http.Request) bool {
	return s.cfg.CreatePassword == "" ||
		subtle.ConstantTimeCompare([]byte(r.FormValue("password")), []byte(s.cfg.CreatePassword)) == 1
}

// msgClosed is shown when the event does not accept changes.
const msgClosed = "Les inscriptions sont closes : contactez les organisateurs pour toute modification."

// volunteerID is v's ID, or 0 for an unknown visitor.
func volunteerID(v *model.Volunteer) int64 {
	if v == nil {
		return 0
	}
	return v.ID
}

// ---- event loading helpers ----

func (s *Server) withEvent(h func(http.ResponseWriter, *http.Request, *model.Event)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Event pages can show the visitor's personal link and contact
		// details: never let a browser or proxy cache them.
		w.Header().Set("Cache-Control", "no-store")
		ev, err := s.store.EventBySlug(r.Context(), r.PathValue("slug"))
		if errors.Is(err, store.ErrNotFound) {
			s.renderError(w, r, http.StatusNotFound, "Cet événement n'existe pas (ou plus). Vérifiez le lien.")
			return
		}
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		h(w, r, ev)
	}
}

func (s *Server) withVolunteer(h func(http.ResponseWriter, *http.Request, *model.Event, *model.Volunteer)) http.HandlerFunc {
	return s.withEvent(func(w http.ResponseWriter, r *http.Request, ev *model.Event) {
		vol, err := s.store.VolunteerByToken(r.Context(), ev.ID, r.PathValue("token"))
		if errors.Is(err, store.ErrNotFound) {
			s.renderError(w, r, http.StatusNotFound, "Ce lien personnel n'est pas (ou plus) valide.")
			return
		}
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		h(w, r, ev, vol)
	})
}

func eventURL(ev *model.Event) string { return "/e/" + ev.Slug }

func meURL(ev *model.Event, v *model.Volunteer) string {
	return eventURL(ev) + "/me/" + v.EditToken
}

func volunteerCookie(ev *model.Event) string { return "v" + strconv.FormatInt(ev.ID, 10) }

func setVolunteerCookie(w http.ResponseWriter, ev *model.Event, v *model.Volunteer) {
	http.SetCookie(w, &http.Cookie{
		Name: volunteerCookie(ev), Value: v.EditToken, Path: eventURL(ev),
		HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 365 * 24 * 3600,
	})
}

// cookieVolunteer returns the volunteer remembered by this browser, if any.
func (s *Server) cookieVolunteer(r *http.Request, ev *model.Event) *model.Volunteer {
	c, err := r.Cookie(volunteerCookie(ev))
	if err != nil {
		return nil
	}
	v, err := s.store.VolunteerByToken(r.Context(), ev.ID, c.Value)
	if err != nil {
		return nil
	}
	return v
}

// planning loads the planning of an event: stands, slots and sign-ups, with
// no moment. The screens and files that never show moments (the sign-up form,
// the CSV, the PDF, the e-mails, the calendar file) use it, so that a moment
// does not add a column or change how they write times.
func (s *Server) planning(ctx context.Context, ev *model.Event, myID int64) (*model.Planning, error) {
	p, _, err := s.loadPlanning(ctx, ev, myID, false)
	return p, err
}

// planningWithMoments is for the pages that show moments: the event page and
// the organizer page. It also returns the moments, by start and then by end,
// so that the page does not read them a second time.
func (s *Server) planningWithMoments(ctx context.Context, ev *model.Event, myID int64) (*model.Planning, []model.Moment, error) {
	return s.loadPlanning(ctx, ev, myID, true)
}

func (s *Server) loadPlanning(ctx context.Context, ev *model.Event, myID int64, withMoments bool) (*model.Planning, []model.Moment, error) {
	stands, err := s.store.ListStands(ctx, ev.ID)
	if err != nil {
		return nil, nil, err
	}
	slots, err := s.store.ListSlots(ctx, ev.ID)
	if err != nil {
		return nil, nil, err
	}
	var moments []model.Moment
	if withMoments {
		if moments, err = s.store.ListMoments(ctx, ev.ID); err != nil {
			return nil, nil, err
		}
	}
	signups, err := s.store.ListSignups(ctx, ev.ID)
	if err != nil {
		return nil, nil, err
	}
	lists, err := s.store.ListPledgeLists(ctx, ev.ID)
	if err != nil {
		return nil, nil, err
	}
	pledges, err := s.store.ListPledges(ctx, ev.ID)
	if err != nil {
		return nil, nil, err
	}
	p := model.BuildPlanning(stands, slots, moments, signups, myID, ev.IsOpen())
	p.AddPledges(lists, pledges)
	return p, moments, nil
}

// ---- event page (overview, "Mes créneaux") ----

type eventPage struct {
	Common
	Event    *model.Event
	P        *model.Planning
	Tab      string // grid, me
	TodoOnly bool
	EventURL string
	Me       *model.Volunteer
	MeURL    string
	MeAbsURL string
	Welcome  bool
	MyP      *model.Planning // "Mes créneaux": the planning restricted to my slots
}

func (s *Server) eventPage(w http.ResponseWriter, r *http.Request, ev *model.Event) {
	s.showEvent(w, r, ev, s.cookieVolunteer(r, ev), false)
}

func (s *Server) mePage(w http.ResponseWriter, r *http.Request, ev *model.Event, vol *model.Volunteer) {
	setVolunteerCookie(w, ev, vol)
	s.showEvent(w, r, ev, vol, true)
}

func (s *Server) showEvent(w http.ResponseWriter, r *http.Request, ev *model.Event, me *model.Volunteer, meTab bool) {
	p, _, err := s.planningWithMoments(r.Context(), ev, volunteerID(me))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	data := eventPage{
		Common:   s.common(w, r, ev.Title),
		Event:    ev,
		P:        p,
		Tab:      "grid",
		TodoOnly: r.URL.Query().Get("todo") == "1",
		EventURL: eventURL(ev),
		Me:       me,
	}
	// The personal link has no card: it is secret, and nobody pastes it.
	if !meTab {
		data.Share = &shareCard{Description: shareDescription(ev, p, s.now()), URL: s.absURL(r, eventURL(ev))}
	}
	if me != nil {
		data.MeURL = meURL(ev, me)
		data.MeAbsURL = s.absURL(r, data.MeURL)
		data.Welcome = r.URL.Query().Get("welcome") == "1"
	}
	if meTab {
		data.Tab = "me"
		data.MyP = p.Mine()
	}
	s.render(w, r, http.StatusOK, eventView(data))
}

// ---- sign-up ----

type signupPage struct {
	Common
	Event    *model.Event
	EventURL string
	Slot     *model.SlotView
	Me       *model.Volunteer
	Form     volunteerForm
	Error    string
	// Overlaps lists the visitor's existing sign-ups at the same time, to
	// warn them before they confirm.
	Overlaps []*model.SlotView
}

// loadSlotView returns a slot with its sign-ups, and the visitor's other
// sign-ups that overlap it.
func (s *Server) loadSlotView(ctx context.Context, ev *model.Event, slotID, myID int64) (*model.SlotView, []*model.SlotView, error) {
	p, err := s.planning(ctx, ev, myID)
	if err != nil {
		return nil, nil, err
	}
	sv := p.Slot(slotID)
	if sv == nil {
		return nil, nil, store.ErrNotFound
	}
	return sv, p.MyOverlaps(sv), nil
}

func (s *Server) signupForm(w http.ResponseWriter, r *http.Request, ev *model.Event) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	me := s.cookieVolunteer(r, ev)
	data := signupPage{Common: s.common(w, r, "Inscription"), Event: ev, EventURL: eventURL(ev), Me: me}
	if me != nil {
		data.Form = volunteerForm{Name: me.Name, Phone: me.Phone}
	}
	sv, overlaps, err := s.loadSlotView(r.Context(), ev, id, volunteerID(me))
	if s.storeError(w, r, err) {
		return
	}
	data.Slot, data.Overlaps = sv, overlaps
	if isHTMX(r) {
		s.render(w, r, http.StatusOK, signupDialog(data))
		return
	}
	s.render(w, r, http.StatusOK, signupView(data))
}

func (s *Server) signupSubmit(w http.ResponseWriter, r *http.Request, ev *model.Event) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	// Honeypot: bots fill every field, humans never see this one.
	if r.FormValue("website") != "" {
		redirect(w, r, eventURL(ev))
		return
	}
	me := s.cookieVolunteer(r, ev)
	form := readVolunteerForm(r)
	if err := form.validate(); err != nil {
		s.signupFailed(w, r, ev, id, me, form, http.StatusBadRequest, err.Error())
		return
	}
	req := store.SignupRequest{EventID: ev.ID, SlotID: id, Name: form.Name, Phone: form.Phone, Comment: form.Comment}
	if me != nil {
		req.EditToken = me.EditToken
	}
	res, err := s.store.SignUp(r.Context(), req)
	if msg, ok := userMessage(err); ok { // full slot, already signed up, event closed
		s.signupFailed(w, r, ev, id, me, form, http.StatusConflict, msg)
		return
	}
	if s.storeError(w, r, err) {
		return
	}

	setVolunteerCookie(w, ev, res.Volunteer)
	s.notifySignup(r.Context(), r, ev, res.Volunteer, id, form.Comment, false)
	if res.NewVolunteer {
		redirect(w, r, meURL(ev, res.Volunteer)+"?welcome=1")
		return
	}
	msg := fmt.Sprintf("C'est noté ! Vous êtes inscrit·e de %s à %s. Merci !", hm(res.Slot.StartsAt), hm(res.Slot.EndsAt))
	kind := "success"
	if len(res.Overlapping) > 0 {
		kind = "warning"
		msg += fmt.Sprintf(" Attention : ce créneau chevauche un autre de vos créneaux (%s – %s).",
			hm(res.Overlapping[0].StartsAt), hm(res.Overlapping[0].EndsAt))
	}
	setFlash(w, kind, msg)
	redirect(w, r, eventURL(ev))
}

// signupFailed shows the sign-up form again with the visitor's input and an
// error. It is always a full page: the form is posted without htmx.
func (s *Server) signupFailed(w http.ResponseWriter, r *http.Request, ev *model.Event, slotID int64, me *model.Volunteer, form volunteerForm, status int, msg string) {
	sv, overlaps, err := s.loadSlotView(r.Context(), ev, slotID, volunteerID(me))
	if s.storeError(w, r, err) {
		return
	}
	s.render(w, r, status, signupView(signupPage{
		Common: Common{Title: "Inscription"}, Event: ev, EventURL: eventURL(ev),
		Slot: sv, Overlaps: overlaps, Me: me, Form: form, Error: msg,
	}))
}

// ---- stand details ----

type standPage struct {
	Common
	EventURL string
	Stand    *model.Stand
}

// standInfo shows a stand's full description ("Voir plus" in the overview),
// as a dialog with htmx or as a page.
func (s *Server) standInfo(w http.ResponseWriter, r *http.Request, ev *model.Event) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	stands, err := s.store.ListStands(r.Context(), ev.ID)
	if s.storeError(w, r, err) {
		return
	}
	var st *model.Stand
	for i := range stands {
		if stands[i].ID == id {
			st = &stands[i]
		}
	}
	if st == nil {
		s.renderError(w, r, http.StatusNotFound, "Stand introuvable.")
		return
	}
	data := standPage{Common: s.common(w, r, st.Name), EventURL: eventURL(ev), Stand: st}
	if isHTMX(r) {
		s.render(w, r, http.StatusOK, standDialog(data))
		return
	}
	s.render(w, r, http.StatusOK, standView(data))
}

// ---- volunteer self-service ----

func (s *Server) meUpdate(w http.ResponseWriter, r *http.Request, ev *model.Event, vol *model.Volunteer) {
	if !ev.IsOpen() {
		setFlash(w, "error", msgClosed)
		redirect(w, r, meURL(ev, vol))
		return
	}
	form := readVolunteerForm(r)
	if err := form.validate(); err != nil {
		setFlash(w, "error", err.Error())
		redirect(w, r, meURL(ev, vol))
		return
	}
	vol.Name, vol.Phone = form.Name, form.Phone
	if s.storeError(w, r, s.store.UpdateVolunteer(r.Context(), vol)) {
		return
	}
	setFlash(w, "success", "Vos coordonnées ont été mises à jour.")
	redirect(w, r, meURL(ev, vol))
}

func (s *Server) meCancel(w http.ResponseWriter, r *http.Request, ev *model.Event, vol *model.Volunteer) {
	id, ok := s.pathID(w, r)
	if !ok {
		return
	}
	if !ev.IsOpen() {
		setFlash(w, "error", msgClosed)
		redirect(w, r, meURL(ev, vol))
		return
	}
	slotID, err := s.store.CancelSignup(r.Context(), vol.ID, id)
	if s.storeError(w, r, err) {
		return
	}
	s.notifySignup(r.Context(), r, ev, vol, slotID, "", true)
	setFlash(w, "info", "Votre inscription a été annulée.")
	redirect(w, r, meURL(ev, vol))
}

// meRenew replaces the volunteer's personal link, for when it was shared
// by mistake: the old link stops working at once.
func (s *Server) meRenew(w http.ResponseWriter, r *http.Request, ev *model.Event, vol *model.Volunteer) {
	if s.storeError(w, r, s.store.RenewVolunteerToken(r.Context(), vol)) {
		return
	}
	setVolunteerCookie(w, ev, vol)
	setFlash(w, "success", "Voici votre nouveau lien personnel : l'ancien ne fonctionne plus. Pensez à le garder.")
	redirect(w, r, meURL(ev, vol))
}

// forget clears the volunteer cookie ("ce n'est pas moi" on a shared device).
func (s *Server) forget(w http.ResponseWriter, r *http.Request, ev *model.Event) {
	http.SetCookie(w, &http.Cookie{Name: volunteerCookie(ev), Path: eventURL(ev), MaxAge: -1})
	setFlash(w, "info", "Cet appareil ne vous reconnaît plus. Votre lien personnel reste valable.")
	redirect(w, r, eventURL(ev))
}
