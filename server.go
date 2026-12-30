package main

import (
	"embed"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed web
var web embed.FS

type App struct {
	st     *Store
	jf     *JF
	mail   *Mailer
	auth   *Auth
	signup sync.Mutex // une inscription à la fois : le nombre d'utilisations d'une invitation ne peut pas être dépassé
	dates  sync.Mutex // une seule mise à jour des expirations à la fois
	limits limiter
	bg     sync.WaitGroup
	track  tracker
	homeAt time.Time     // dernière lecture des écrans d'accueil à donner
	pause  time.Duration // entre deux mails d'annonce
	tags   string        // adresse de la liste des versions publiées
	notes  string        // adresse des notes de version
	update atomic.Value  // version plus récente publiée ; vide : à jour
}

// httpErr : message destiné à la personne. Toute autre erreur est notée dans le journal et remplacée par un texte neutre.
type httpErr struct {
	code int
	msg  string
}

func (e httpErr) Error() string { return e.msg }

func bad(m string) error { return httpErr{400, m} }

type handler func(w http.ResponseWriter, r *http.Request) (any, error)

func (a *App) api(fn handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != "GET" && !sameSite(r) {
			reply(w, 403, map[string]string{"erreur": "Demande refusée : elle ne vient pas de cette page."})
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		out, err := fn(w, r)
		if err != nil {
			var h httpErr
			if !errors.As(err, &h) {
				logf("%s %s : %v", r.Method, r.URL.Path, err)
				h = httpErr{502, "L'opération a échoué : " + shortErr(err)}
				if !strings.HasPrefix(r.URL.Path, "/api/admin/") {
					h.msg = "Le service ne répond pas pour le moment. Réessaie dans quelques minutes."
				}
			}
			reply(w, h.code, map[string]string{"erreur": h.msg})
			return
		}
		if out == nil {
			out = map[string]bool{"ok": true}
		}
		reply(w, 200, out)
	}
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// sameSite : en plus du cookie SameSite, l'origine doit être la nôtre et l'en-tête propre à nos pages présent.
func sameSite(r *http.Request) bool {
	if r.Header.Get("X-Inscriptions") != "1" || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return false
	}
	u, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && u.Host != "" && strings.EqualFold(u.Host, r.Host)
}

func read(r *http.Request, v any) error {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return bad("Demande illisible.")
	}
	return nil
}

func (a *App) settings() (c Settings) { a.st.view(func(s *State) { c = s.Settings }); return c }

func (a *App) log(kind, text, by string) {
	if err := a.st.edit(func(s *State) error { s.log(kind, text, by); return nil }); err != nil {
		logf("activité non enregistrée : %v", err)
	}
}

// limiter : nombre d'actions par heure.
type limiter struct {
	mu sync.Mutex
	m  map[string][]time.Time
}

func (l *limiter) ok(key string, n int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.m == nil {
		l.m = map[string][]time.Time{}
	}
	keep := l.m[key][:0]
	for _, t := range l.m[key] {
		if time.Since(t) < time.Hour {
			keep = append(keep, t)
		}
	}
	if len(keep) >= n {
		l.m[key] = keep
		return false
	}
	l.m[key] = append(keep, time.Now())
	return true
}

// full dit si la limite est atteinte, sans compter d'essai.
func (l *limiter) full(key string, n int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	c := 0
	for _, t := range l.m[key] {
		if time.Since(t) < time.Hour {
			c++
		}
	}
	return c >= n
}

func (l *limiter) sweep() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, v := range l.m {
		if len(v) == 0 || time.Since(v[len(v)-1]) > time.Hour {
			delete(l.m, k)
		}
	}
}

// isAdmin : administrateur de Jellyfin, ou compte coché « Accès admin ». Les deux ont les mêmes droits ; personne d'autre n'entre.
func (a *App) isAdmin(u JUser) (ok bool) {
	a.st.view(func(s *State) {
		m := s.Users[u.ID]
		ok = !u.is("IsDisabled") && (m != nil && m.Admin || u.is("IsAdministrator"))
	})
	return ok
}

type me struct {
	JUser
	key   string
	admin bool
}

// session retrouve la personne connectée, et revérifie à chaque demande que son compte existe et n'est pas désactivé.
func (a *App) session(r *http.Request) (me, error) {
	s, k := a.auth.get(r, time.Duration(a.settings().SessionMinutes)*time.Minute)
	if s == nil {
		return me{}, httpErr{401, "Connecte-toi pour continuer."}
	}
	u, err := a.jf.user(s.user, 20*time.Second)
	if err != nil || u.is("IsDisabled") {
		if err == nil || !strings.Contains(err.Error(), "ne répond pas") {
			a.auth.closeUser(s.user, "")
		}
		return me{}, httpErr{401, "Connecte-toi pour continuer."}
	}
	if !a.isAdmin(u) {
		a.auth.closeUser(s.user, "")
		return me{}, httpErr{401, "Connecte-toi pour continuer."}
	}
	return me{u, k, true}, nil
}

func (a *App) withAdmin(fn func(m me, w http.ResponseWriter, r *http.Request) (any, error)) http.HandlerFunc {
	return a.api(func(w http.ResponseWriter, r *http.Request) (any, error) {
		m, err := a.session(r)
		if err != nil {
			return nil, err
		}
		if !m.admin {
			return nil, httpErr{403, "Ce compte n'a pas accès à l'administration."}
		}
		return fn(m, w, r)
	})
}

// login vérifie un mot de passe avec la protection contre les essais répétés.
func (a *App) login(r *http.Request, name, pw string) (JUser, error) {
	ip := clientIP(r)
	wait, alert := a.auth.allow(ip, name)
	if wait > 0 {
		return JUser{}, httpErr{429, "Trop d'essais. Réessaie dans " + plural(int(wait.Minutes())+1, "minute") + "."}
	}
	u, err := a.jf.check(name, pw)
	if err != nil {
		if err != errAuth {
			a.auth.refund(ip, name)
			return JUser{}, err
		}
		if alert != "" {
			a.log("Sécurité", alert, "Par le système")
		}
		return JUser{}, httpErr{403, "Identifiant ou mot de passe incorrect."}
	}
	a.auth.success(ip, name)
	return u, nil
}

func page(name string) http.HandlerFunc {
	b, err := web.ReadFile("web/" + name)
	if err != nil {
		panic(err)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Write(b)
	}
}

func webFile(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.PathValue("file"), ".html") || r.PathValue("file") == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", `"`+version+buildID+`"`)
	http.FileServerFS(web).ServeHTTP(w, r)
}
func (a *App) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", a.page("admin.html"))
	m.HandleFunc("GET /connexion", a.page("connexion.html"))
	m.HandleFunc("GET /mon-compte", a.page("mon-compte.html"))
	m.HandleFunc("GET /invite/{code}", a.page("invitation.html"))
	m.HandleFunc("GET /reinitialiser", a.page("reinitialiser.html"))
	m.HandleFunc("GET /mot-de-passe-oublie", a.page("oubli.html")) // lien posé sur la page de connexion de Jellyfin
	m.HandleFunc("GET /aide", a.page("manuel.html"))               // lisible même quand Jellyfin, donc la connexion, est en panne
	m.HandleFunc("GET /web/{file}", webFile)
	m.HandleFunc("GET /web/logo.png", a.logoFile)
	m.Handle("GET /my/account", http.RedirectHandler("/mon-compte", http.StatusFound))
	m.HandleFunc("GET /sante", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	a.publicRoutes(m)
	a.adminRoutes(m)
	return secure(m)
}

// secure ajoute les protections communes à toutes les réponses.
func secure(m http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https:; connect-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer") // une adresse d'invitation ne fuit pas vers un autre site
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("X-Robots-Tag", "noindex, nofollow")
		if isHTTPS(r) {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		m.ServeHTTP(w, r)
	})
}
