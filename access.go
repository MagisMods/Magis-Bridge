package main

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// A link can carry a password. It is stretched into a key that both sides
// hold, and requests prove that key for one host only, so a proof sent to one
// address cannot be used at another. The password itself is never stored.
const (
	passwordRounds = 210000
	minPassword    = 6
)

var errPassword = fmt.Errorf("This link needs the correct password.")

func passwordAuth(key, password string) (string, error) {
	if password == "" {
		return "", nil
	}
	if utf8.RuneCountInString(password) < minPassword || len(password) > 200 {
		return "", fmt.Errorf("Use a password with at least %d characters", minPassword)
	}
	salt := sha256.Sum256([]byte("magis-password-1\n" + key))
	b, e := pbkdf2.Key(sha256.New, password, salt[:], passwordRounds, 32)
	return hex.EncodeToString(b), e
}
func validAuth(a string) bool {
	b, e := hex.DecodeString(a)
	return e == nil && (len(b) == 0 || len(b) == 32)
}
func proof(auth, kind, host string) string {
	h := hmac.New(sha256.New, []byte(auth))
	fmt.Fprintf(h, "magis-%s-1\n%s", kind, strings.ToLower(host))
	return hex.EncodeToString(h.Sum(nil))
}

// linkAuths holds the keys of protected links this app opened.
var linkAuths sync.Map // share key to auth

func rememberAuth(key, auth string) {
	if auth != "" && validAuth(auth) {
		linkAuths.Store(key, auth)
	}
}
func linkAuth(key string) string {
	v, _ := linkAuths.Load(key)
	s, _ := v.(string)
	return s
}

// withAuth adds the proof for a protected link. It returns the request
// unchanged for every other one.
func withAuth(r *http.Request) *http.Request {
	key, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	auth := linkAuth(key)
	if auth == "" {
		return r
	}
	host := r.Host
	if host == "" {
		host = r.URL.Host
	}
	r = r.Clone(r.Context())
	r.Header.Set("X-Magis-Auth", proof(auth, "auth", host))
	return r
}

// guesses slows down repeated wrong passwords from one address. The table is
// bounded and forgets addresses after ten minutes.
type guessLimit struct {
	sync.Mutex
	from map[string]*guessCount
	slow chan struct{} // password stretching is expensive, so two at a time
}
type guessCount struct {
	n    int
	last time.Time
}

const freeGuesses = 8

var guesses = guessLimit{from: map[string]*guessCount{}, slow: make(chan struct{}, 2)}

func (g *guessLimit) blocked(from string) bool {
	g.Lock()
	defer g.Unlock()
	x := g.from[from]
	return x != nil && x.n >= freeGuesses && time.Since(x.last) < 30*time.Second
}
func (g *guessLimit) wrong(from string) {
	g.Lock()
	defer g.Unlock()
	if len(g.from) >= 4096 {
		for k, x := range g.from {
			if time.Since(x.last) > 10*time.Minute {
				delete(g.from, k)
			}
		}
		if len(g.from) >= 4096 {
			clear(g.from)
		}
	}
	x := g.from[from]
	if x == nil || time.Since(x.last) > 10*time.Minute {
		x = &guessCount{}
		g.from[from] = x
	}
	x.n++
	x.last = time.Now()
}

type remoteKey struct{}

// remoteOf is the visitor's address. Behind the sharing service the connection
// itself comes from a relay, so the listener records the original address.
func remoteOf(r *http.Request) string {
	if s, ok := r.Context().Value(remoteKey{}).(string); ok {
		return s
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	return host
}

// allowed checks a request against a protected link. key names the browser
// cookie; files added later use the cookie of the link they belong to.
func allowed(w http.ResponseWriter, r *http.Request, key, auth string) bool {
	if auth == "" {
		return true
	}
	from := remoteOf(r)
	cookie := "magis_" + revokedID(key)
	given := r.Header.Get("X-Magis-Auth")
	kind := "auth"
	if given == "" {
		if c, e := r.Cookie(cookie); e == nil {
			given, kind = c.Value, "cookie"
		}
	}
	if guesses.blocked(from) {
		w.Header().Set("Retry-After", "30")
		http.Error(w, "Too many wrong passwords. Try again in 30 seconds.", 429)
		return false
	}
	if given != "" {
		if hmac.Equal([]byte(given), []byte(proof(auth, kind, r.Host))) {
			return true
		}
		if kind == "auth" { // an old cookie after a password change is not a guess
			guesses.wrong(from)
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Magis-Share", "password")
	page := strings.Count(strings.Trim(r.URL.Path, "/"), "/") == 0
	if !page {
		http.Error(w, "Password needed", 401)
		return false
	}
	message := ""
	if r.Method == "POST" {
		r.Body = http.MaxBytesReader(w, r.Body, 2048)
		guesses.slow <- struct{}{}
		got, e := passwordAuth(key, r.PostFormValue("password"))
		<-guesses.slow
		if e == nil && hmac.Equal([]byte(got), []byte(auth)) {
			http.SetCookie(w, &http.Cookie{Name: cookie, Value: proof(auth, "cookie", r.Host), Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode})
			w.Header().Del("X-Magis-Share")
			http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
			return false
		}
		guesses.wrong(from)
		message = "That password is not correct."
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	w.WriteHeader(401)
	io.WriteString(w, strings.Replace(passwordPage, "__MESSAGE__", html.EscapeString(message), 1))
	return false
}

const passwordPage = `<!doctype html><html lang=en><meta charset=utf-8><meta name=viewport content="width=device-width"><title>Magis Bridge</title>
<style>body{margin:0;min-height:100vh;display:grid;place-items:center;background:#202020;color:#eee;font:15px "Segoe UI",Arial,sans-serif}form{width:min(340px,86vw);padding:26px;border:1px solid #505050;border-radius:10px;background:#282828}h1{font-size:20px;margin:0 0 6px}p{color:#bbb;margin:0 0 16px}label{display:block;margin-bottom:6px}input,button{box-sizing:border-box;width:100%;padding:11px;border-radius:7px;font:inherit}input{border:1px solid #606060;background:#1c1c1c;color:#fff}button{margin-top:12px;border:0;background:#e8e8e8;color:#111;font-weight:600;cursor:pointer}[role=status]{color:#ff9797;min-height:20px;margin-top:10px}</style>
<form method=post><h1>Password needed</h1><p>The sender protected this link.</p><label for=p>Password</label><input id=p name=password type=password autofocus required autocomplete=current-password><button>Open link</button><div role=status>__MESSAGE__</div></form></html>`

// Expiry. The sender stops serving at once, and the list of files tells other
// holders when to stop too.
func expired(at int64) bool { return at > 0 && time.Now().Unix() >= at }
func parseExpiry(hours string) (int64, error) {
	if hours == "" || hours == "0" {
		return 0, nil
	}
	h, e := strconv.ParseFloat(hours, 64)
	if e != nil || !(h > 0 && h <= 24*365) {
		return 0, fmt.Errorf("Choose an expiry between one hour and one year")
	}
	return time.Now().Add(time.Duration(h * float64(time.Hour))).Unix(), nil
}

// watchExpiry stops links whose time has passed.
func watchExpiry(ctx context.Context) {
	for {
		stopExpired()
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
	}
}
func stopExpired() {
	mu.Lock()
	defer mu.Unlock()
	for key, p := range links {
		if p.handler != nil && expired(p.Expires) {
			p.track.finish("expired")
			pauseLink(key)
			writeLog("EXPIRED", p.Name, "The link reached its expiry time.")
		}
	}
}

// shareOptions are chosen while preparing a share. Used under mu.
type shareOptions struct {
	Password string
	Expires  int64
	Parent   string
}

var options shareOptions

// changeAccess sets or clears a link's password and expiry. Transfers that are
// running reconnect with the new rules. Caller holds mu.
func changeAccess(key, password string, clearPassword bool, hours string) error {
	p := links[key]
	if p == nil || p.Parent != "" {
		return fmt.Errorf("Share not found")
	}
	if s.Busy || s.Path != "" {
		return fmt.Errorf("Finish the current preparation first")
	}
	rec := p.savedShare
	if hours != "keep" {
		at, e := parseExpiry(hours)
		if e != nil {
			return e
		}
		rec.Expires = at
	}
	if clearPassword {
		rec.Auth = ""
	} else if password != "" {
		auth, e := passwordAuth(key, password)
		if e != nil {
			return e
		}
		rec.Auth = auth
	}
	running := p.handler != nil || expired(p.Expires)
	for _, k := range append([]string{key}, childrenOf(key)...) {
		q := links[k]
		r := q.savedShare
		r.Auth, r.Expires = rec.Auth, rec.Expires
		if e := saveRecord(r); e != nil {
			return e
		}
		pauseLink(k)
		next := &publication{savedShare: r, count: q.count, size: q.size}
		next.uploaded.Store(q.uploaded.Load())
		links[k] = next
	}
	if running {
		resumeLink(key, "", resumeQuick)
	}
	return nil
}
