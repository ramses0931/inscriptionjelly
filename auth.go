package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const cookieName = "inscriptions"

type Session struct {
	user      string // identifiant Jellyfin
	start, at time.Time
	sure      time.Time // dernier mot de passe redemandé
}

type Auth struct {
	mu       sync.Mutex
	sessions map[string]*Session // clé : empreinte du jeton
	tries    map[string]*tries
	known    map[string]time.Time // compte + adresse déjà connectés avec succès
}

type tries struct {
	n, blocks int
	last      time.Time
	until     time.Time
}

func newAuth() *Auth {
	return &Auth{sessions: map[string]*Session{}, tries: map[string]*tries{}, known: map[string]time.Time{}}
}

func hash(t string) string { h := sha256.Sum256([]byte(t)); return hex.EncodeToString(h[:]) }

// clientIP : l'adresse annoncée n'est crue que si la demande vient du proxy inverse, donc d'une adresse privée.
func clientIP(r *http.Request) string {
	h, _, _ := net.SplitHostPort(r.RemoteAddr)
	peer, err := netip.ParseAddr(h)
	if err != nil {
		return h
	}
	peer = peer.Unmap()
	if private(peer) {
		l := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		if a, err := netip.ParseAddr(strings.TrimSpace(l[len(l)-1])); err == nil {
			peer = a.Unmap()
		}
	}
	if peer.Is6() {
		p, _ := peer.Prefix(64) // une même connexion dispose de tout un /64
		return p.String()
	}
	return peer.String()
}

func private(a netip.Addr) bool { return a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() }

func isHTTPS(r *http.Request) bool {
	h, _, _ := net.SplitHostPort(r.RemoteAddr)
	a, err := netip.ParseAddr(h)
	return r.TLS != nil || err == nil && private(a.Unmap()) && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

const (
	perIP, perUser = 5, 20
	firstBlock     = 15 * time.Minute
)

// blocked dit combien de temps il faut encore attendre. allow compte d'avance l'essai en cours, pour que des essais simultanés ne passent pas la limite.
func (a *Auth) allow(ip, name string) (time.Duration, string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	name = strings.ToLower(strings.TrimSpace(name))
	seen := now.Sub(a.known[name+"|"+ip]) < 60*24*time.Hour
	keys := map[string]int{"ip:" + ip: perIP}
	if name != "" && !seen { // un pirate ne peut pas bloquer le vrai utilisateur depuis son adresse habituelle
		keys["nom:"+name] = perUser
	}
	for k := range keys {
		if t := a.tries[k]; t != nil && now.Before(t.until) {
			return t.until.Sub(now), ""
		}
	}
	alert := ""
	for k, limit := range keys {
		t := a.tries[k]
		if t == nil {
			t = &tries{}
			a.tries[k] = t
		}
		if now.Sub(t.last) > time.Hour {
			t.n = 0
		}
		if now.Sub(t.last) > 48*time.Hour {
			t.blocks = 0
		}
		t.n++
		t.last = now
		if t.n >= limit {
			d := min(firstBlock<<min(t.blocks, 7), 24*time.Hour)
			t.n, t.until = 0, now.Add(d)
			t.blocks++
			alert = fmt.Sprintf("%s, pendant %d minutes", strings.NewReplacer("ip:", "Adresse bloquée après des échecs de connexion : ", "nom:", "Connexions bloquées pour le compte ").Replace(k), int(d.Minutes()))
		}
	}
	return 0, alert
}

// refund annule l'essai compté par allow : Jellyfin n'a pas pu vérifier le mot de passe, ce n'est pas un échec.
func (a *Auth) refund(ip, name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	name = strings.ToLower(strings.TrimSpace(name))
	keys := map[string]int{"ip:" + ip: perIP}
	if name != "" && now.Sub(a.known[name+"|"+ip]) >= 60*24*time.Hour {
		keys["nom:"+name] = perUser
	}
	for k, limit := range keys {
		t := a.tries[k]
		switch {
		case t == nil:
		case now.Before(t.until): // cet essai venait de déclencher le blocage
			t.n, t.until, t.blocks = limit-1, time.Time{}, max(0, t.blocks-1)
		case t.n > 0:
			t.n--
		}
	}
}

func (a *Auth) success(ip, name string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	name = strings.ToLower(strings.TrimSpace(name))
	delete(a.tries, "ip:"+ip)
	delete(a.tries, "nom:"+name)
	if name != "" {
		a.known[name+"|"+ip] = time.Now()
	}
}

// quietPath est appelé tout seul par une page ouverte : il ne prolonge pas la session.
const quietPath = "/api/admin/update"

// open crée une session et pose le cookie.
func (a *Auth) open(w http.ResponseWriter, r *http.Request, user string) {
	t := token() + token()
	now := time.Now()
	a.mu.Lock()
	a.sessions[hash(t)] = &Session{user: user, start: now, at: now}
	a.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: t, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: isHTTPS(r)})
}

func (a *Auth) get(r *http.Request, idle time.Duration) (*Session, string) {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return nil, ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	k := hash(c.Value)
	s := a.sessions[k]
	if s == nil {
		return nil, ""
	}
	now := time.Now()
	if now.Sub(s.at) > idle || now.Sub(s.start) > 12*time.Hour {
		delete(a.sessions, k)
		return nil, ""
	}
	if r.Method != "GET" || r.URL.Path != quietPath {
		s.at = now
	}
	x := *s
	return &x, k
}

func (a *Auth) close(k string) { a.mu.Lock(); delete(a.sessions, k); a.mu.Unlock() }

// closeUser ferme les sessions d'un compte, sauf éventuellement celle en cours.
func (a *Auth) closeUser(user, except string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for k, s := range a.sessions {
		if s.user == user && k != except {
			delete(a.sessions, k)
		}
	}
}

func (a *Auth) sweep() {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	for k, s := range a.sessions {
		if now.Sub(s.start) > 12*time.Hour {
			delete(a.sessions, k)
		}
	}
	for k, t := range a.tries {
		if now.Sub(t.last) > 48*time.Hour && now.After(t.until) {
			delete(a.tries, k)
		}
	}
	for k, t := range a.known {
		if now.Sub(t) > 60*24*time.Hour {
			delete(a.known, k)
		}
	}
}
