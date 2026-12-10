package web

import (
	"bytes"
	"embed"
	"fmt"
	"image"
	"image/draw"
	_ "image/gif" // photos may be GIF, JPEG or PNG
	"image/jpeg"
	_ "image/png"
	"io/fs"
	"math/rand/v2"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
)

// The anti-spam challenge of the creation form: the photo of an animal, and
// a list of animals to pick it from. The photos are in internal/web/captcha,
// named <animal>-<n>.<ext> (chien-1.jpg, chat-2.png…); add more to make the
// challenge harder for bots.

// animal is one answer of the challenge. Its value is the one sent by the
// form.
type animal struct {
	Value int
	Name  string // file name prefix
	Label string // shown in the list
}

// animals, in the order of the list.
var animals = []animal{
	{1, "chien", "chien"},
	{4, "chat", "chat"},
	{3, "elephant", "éléphant"},
	{5, "souris", "souris"},
	{6, "poule", "poule"},
	{2, "vache", "vache"},
}

// challengeCount is the number of animals to recognise to create an event.
const challengeCount = 2

// challengeTTL is how long a visitor has to fill the creation form.
const challengeTTL = 2 * time.Hour

const purposeCaptcha = "captcha"

//go:embed captcha
var captchaFS embed.FS

// captchaPhoto is a decoded photo, ready to be cropped and encoded.
type captchaPhoto struct {
	img image.Image
}

// captchaPhotos lists the photos of each animal, by animal value.
var captchaPhotos = sync.OnceValues(func() (map[int][]captchaPhoto, error) {
	byName := map[string]int{}
	for _, a := range animals {
		byName[a.Name] = a.Value
	}
	out := map[int][]captchaPhoto{}
	err := fs.WalkDir(captchaFS, "captcha", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name, _, _ := strings.Cut(path.Base(p), "-")
		v, ok := byName[name]
		if !ok {
			return fmt.Errorf("captcha photo %s: unknown animal %q", p, name)
		}
		b, err := captchaFS.ReadFile(p)
		if err != nil {
			return err
		}
		img, _, err := image.Decode(bytes.NewReader(b))
		if err != nil {
			return fmt.Errorf("captcha photo %s: %w", p, err)
		}
		out[v] = append(out[v], captchaPhoto{img: img})
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, a := range animals {
		if len(out[a.Value]) == 0 {
			return nil, fmt.Errorf("captcha: no photo of %s in internal/web/captcha", a.Name)
		}
	}
	return out, nil
})

// challengeData is what a challenge token holds. The answer never reaches
// the browser in clear.
type challengeData struct {
	Animal int    `json:"a"`
	Photo  int    `json:"f"`
	Nonce  string `json:"n"`
}

// challenge is one question of the form.
type challenge struct {
	N     int    // 1, 2…: suffix of the form fields
	Token string // sealed challengeData
}

// newChallenges picks challengeCount different animals, each with a random
// photo.
func (s *Server) newChallenges() []challenge {
	photos, err := captchaPhotos()
	if err != nil {
		panic(err) // checked by New
	}
	order := rand.Perm(len(animals))
	out := make([]challenge, 0, challengeCount)
	for i := 0; i < challengeCount && i < len(order); i++ {
		a := animals[order[i]]
		d := challengeData{Animal: a.Value, Photo: rand.IntN(len(photos[a.Value])), Nonce: randomID(12)}
		tok, err := s.seal.seal(purposeCaptcha, d, s.now().Add(challengeTTL))
		if err != nil {
			panic(err)
		}
		out = append(out, challenge{N: i + 1, Token: tok})
	}
	return out
}

// captchaImage serves the photo of a challenge. The image is cropped at
// random and encoded again on each request, so that its bytes never match
// a known file.
func (s *Server) captchaImage(w http.ResponseWriter, r *http.Request) {
	var d challengeData
	if err := s.seal.open(purposeCaptcha, r.PathValue("token"), s.now(), &d); err != nil {
		http.Error(w, "image expirée : rechargez la page", http.StatusNotFound)
		return
	}
	photos, _ := captchaPhotos()
	list := photos[d.Animal]
	if d.Photo < 0 || d.Photo >= len(list) {
		http.NotFound(w, r)
		return
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, randomCrop(list[d.Photo].img), &jpeg.Options{Quality: 70 + rand.IntN(20)}); err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("Cache-Control", "no-store")
	buf.WriteTo(w)
}

// randomCrop cuts up to 5% from each side of img.
func randomCrop(img image.Image) image.Image {
	b := img.Bounds()
	cut := func(n int) int { return rand.IntN(n/20 + 1) }
	r := image.Rect(b.Min.X+cut(b.Dx()), b.Min.Y+cut(b.Dy()), b.Max.X-cut(b.Dx()), b.Max.Y-cut(b.Dy()))
	out := image.NewRGBA(image.Rect(0, 0, r.Dx(), r.Dy()))
	draw.Draw(out, out.Bounds(), img, r.Min, draw.Src)
	return out
}

// errChallenge is shown when an animal is wrong, missing or expired.
const errChallenge = userError("Anti-spam : un des animaux n'est pas le bon. Regardez bien les nouvelles photos et réessayez.")

// checkChallenges checks the answers of the form. Each challenge can be
// answered only once, so that one solved by a person cannot be replayed by
// a bot.
func (s *Server) checkChallenges(r *http.Request) error {
	now := s.now()
	ok := true
	var nonces []string
	for i := 1; i <= challengeCount; i++ {
		n := strconv.Itoa(i)
		var d challengeData
		if err := s.seal.open(purposeCaptcha, r.FormValue("captcha_"+n), now, &d); err != nil {
			ok = false
			continue
		}
		nonces = append(nonces, d.Nonce)
		if r.FormValue("anti_"+n) != strconv.Itoa(d.Animal) {
			ok = false
		}
	}
	// Burn the challenges even when an answer is wrong: a bot cannot retry
	// the same photos until it guesses right.
	for _, n := range nonces {
		if !s.usedNonces.use(n, now, now.Add(challengeTTL)) {
			ok = false
		}
	}
	if !ok {
		return errChallenge
	}
	return nil
}

// nonceSet remembers the challenges already answered, until they expire.
// It lives in memory: a restart forgets it, but challenges are short-lived.
type nonceSet struct {
	mu   sync.Mutex
	seen map[string]time.Time // nonce -> expiry
}

// maxNonces bounds the memory used by nonceSet.
const maxNonces = 100000

func newNonceSet() *nonceSet { return &nonceSet{seen: map[string]time.Time{}} }

// use records nonce and reports whether it was new.
func (n *nonceSet) use(nonce string, now, expires time.Time) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.seen) >= maxNonces {
		for k, exp := range n.seen {
			if now.After(exp) {
				delete(n.seen, k)
			}
		}
		if len(n.seen) >= maxNonces {
			return false // under attack: refuse rather than forget
		}
	}
	if _, dup := n.seen[nonce]; dup {
		return false
	}
	n.seen[nonce] = expires
	return true
}
