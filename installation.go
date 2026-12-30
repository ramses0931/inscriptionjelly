package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Assistant de première installation : servi seulement quand il n'y a ni données ni base jfa-go à reprendre.
// Le premier qui ouvre la page fait l'installation ; il lui faut un compte administrateur de Jellyfin.
type wizard struct {
	st     *Store
	plain  string // faux serveur de mail, pour les essais seulement
	mu     sync.Mutex
	limits limiter
	done   chan struct{}
}

func newWizard(st *Store) *wizard {
	return &wizard{st: st, plain: os.Getenv("FAUX_SMTP"), done: make(chan struct{})}
}

// install sert l'assistant jusqu'à la fin de l'installation, puis libère le port pour l'application.
func install(ctx context.Context, st *Store, addr string) error {
	x := newWizard(st)
	srv := &http.Server{Addr: addr, Handler: x.routes(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 120 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32 << 10}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		select {
		case <-ctx.Done():
		case <-x.done:
		}
		c, end := context.WithTimeout(context.Background(), 8*time.Second)
		defer end()
		srv.Shutdown(c)
	}()
	logf("aucune donnée : ouvre l'application dans un navigateur pour faire la première installation (%s)", addr)
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		return err
	}
	<-closed // la dernière réponse est partie
	return nil
}

func (x *wizard) routes() http.Handler {
	m := http.NewServeMux()
	m.HandleFunc("GET /{$}", page("installation.html"))
	m.Handle("GET /", http.RedirectHandler("/", http.StatusFound))
	m.HandleFunc("GET /web/{file}", webFile)
	m.HandleFunc("GET /sante", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	none := func(w http.ResponseWriter, r *http.Request) {
		reply(w, 404, map[string]string{"erreur": "L'installation n'est pas terminée."})
	}
	m.HandleFunc("GET /api/", none)
	m.HandleFunc("POST /api/", none)
	on := func(path string, fn func(q setupReq) (any, error)) {
		m.HandleFunc("POST /api/installation/"+path, (&App{}).api(func(w http.ResponseWriter, r *http.Request) (any, error) {
			var q setupReq
			if err := read(r, &q); err != nil {
				return nil, err
			}
			ip := "installation:" + clientIP(r)
			if x.limits.full(ip, 20) { // ni recherche de mot de passe, ni envois en série
				return nil, httpErr{429, "Trop d'essais. Réessaie dans une heure, ou redémarre le conteneur."}
			}
			if q.Logo == "" {
				q.Logo = noLogo
			}
			var err error
			if q.Logo, err = cleanLogo(q.Logo); err != nil {
				return nil, err
			}
			v, err := fn(q)
			if err != nil || path == "mail" || path == "mail-simple" {
				x.limits.ok(ip, 20)
			}
			return v, err
		}))
	}
	on("debut", func(q setupReq) (any, error) { return map[string]any{"backups": x.st.backups()}, nil })
	on("jellyfin", x.jellyfin)
	on("mail", x.mail)
	on("mail-simple", x.mailSetup)
	on("fournisseur", func(q setupReq) (any, error) { return (&Mailer{plain: x.plain}).askProvider(q.Mail), nil })
	on("fin", x.finish)
	on("restaurer", x.restore)
	return secure(m)
}

type setupReq struct {
	Tech, SMTP, To, Mail, Model, Name, Logo string
	New                                     *refReq // compte modèle à créer, à la place de Model
	Values                                  json.RawMessage
}

func setupSettings(raw json.RawMessage) (Settings, error) {
	c, err := Settings{ServerName: "Jellyfin", SessionMinutes: 30, PwMin: 8, PwUpper: 1, PwNumber: 1, SMTPPort: 465, SMTPEnc: "ssl", Welcome: true, ExpiryMail: true, ReminderDays: 3, NewYears: 1, Subjects: map[string]string{}}.merge(raw)
	if err != nil {
		return c, bad(err.Error())
	}
	if c.SMTPHost == "" { // mails remis à plus tard
		c.Welcome, c.ExpiryMail, c.ReminderDays = false, false, 0
	}
	return c, nil
}

func (x *wizard) state(c Settings, q setupReq) *State {
	return &State{Version: 1, Logo: q.Logo, Users: map[string]*User{}, Messages: map[string]string{}, Settings: c, Secrets: map[string]string{"jellyfin": x.st.seal(q.Tech), "smtp": x.st.seal(q.SMTP)}}
}

// connect vérifie la liaison avec Jellyfin et rend la liste des comptes.
func (x *wizard) connect(c Settings, q setupReq) (*JF, []JUser, error) {
	if !webURL(c.JellyfinURL) {
		return nil, nil, bad("L'adresse de Jellyfin n'est pas valide. Exemple : http://192.168.1.10:8096")
	}
	if c.JellyfinUser == "" || q.Tech == "" {
		return nil, nil, bad("Écris l'identifiant et le mot de passe d'un administrateur de Jellyfin.")
	}
	j := newJF(&Store{key: x.st.key, s: x.state(c, q)})
	j.client.Timeout = 12 * time.Second
	l, err := j.users(0)
	if err != nil {
		return nil, nil, bad("Connexion à Jellyfin impossible : " + shortErr(err) + ".")
	}
	return j, l, nil
}

func (x *wizard) jellyfin(q setupReq) (any, error) {
	var c Settings
	if json.Unmarshal(q.Values, &c) != nil {
		return nil, bad("Demande illisible.")
	}
	c.JellyfinURL, c.JellyfinUser = strings.TrimRight(strings.TrimSpace(c.JellyfinURL), "/"), strings.TrimSpace(c.JellyfinUser)
	j, l, err := x.connect(c, q)
	if err != nil {
		return nil, err
	}
	type row struct {
		ID, Name   string
		Admin, Off bool
		Last       *time.Time
		Rights     rights
	}
	folders, err := j.folders()
	if err != nil {
		return nil, bad("Bibliothèques illisibles : " + shortErr(err) + ".")
	}
	rows := []row{}
	for _, u := range l {
		rows = append(rows, row{u.ID, u.Name, u.is("IsAdministrator"), u.is("IsDisabled"), u.seen(), rightsOf(u.Policy, folders)})
	}
	var info struct{ ServerName, Version string }
	j.raw("GET", "/System/Info/Public", "", "inscriptions-service", nil, &info)
	return map[string]any{"users": rows, "folders": folders, "server": displayName(info.ServerName), "version": info.Version}, nil
}

func (x *wizard) mail(q setupReq) (any, error) {
	c, err := setupSettings(q.Values)
	if err != nil {
		return nil, err
	}
	m := &Mailer{st: &Store{key: x.st.key, s: x.state(c, q)}, plain: x.plain}
	if err = m.send(q.To, "Mail d'essai", essai, nil); err != nil {
		return nil, bad("Mail non envoyé : " + strings.TrimSuffix(shortErr(err), ".") + ".")
	}
	return nil, nil
}

// mailSetup trouve les réglages à partir de l'adresse et envoie l'essai.
func (x *wizard) mailSetup(q setupReq) (any, error) {
	c, err := setupSettings(q.Values)
	if err != nil {
		return nil, err
	}
	m := &Mailer{st: &Store{key: x.st.key, s: x.state(c, q)}, plain: x.plain}
	c, pass, err := m.setup(c, q.Mail, q.SMTP, q.To)
	if err != nil {
		return nil, err
	}
	return map[string]any{"smtpHost": c.SMTPHost, "smtpPort": c.SMTPPort, "smtpEnc": c.SMTPEnc, "smtpUser": c.SMTPUser, "imapHost": c.IMAPHost, "fromMail": c.FromMail, "smtp": pass}, nil
}

func (x *wizard) finish(q setupReq) (any, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.st.s != nil {
		return nil, bad("L'installation est déjà terminée.")
	}
	c, err := setupSettings(q.Values)
	if err != nil {
		return nil, err
	}
	j, l, err := x.connect(c, q)
	if err != nil {
		return nil, err
	}
	s := x.state(c, q)
	for _, u := range l {
		s.user(u.ID).Name = u.Name
	}
	if q.New == nil && q.Model == "" {
		return nil, bad("Choisis les droits des nouveaux comptes.")
	}
	ref := refReq{User: q.Model}
	if q.New != nil {
		ref = *q.New
		ref.User = ""
	}
	p, err := j.reference(ref)
	if err != nil {
		var known httpErr
		if errors.As(err, &known) {
			return nil, err
		}
		return nil, bad("Compte modèle non enregistré : " + shortErr(err) + ".")
	}
	s.Profiles = []*Profile{p}
	s.user(p.ID).Name = p.From
	s.log("", "Première installation terminée", "Par l'assistant d'installation")
	if err = x.st.init(s); err != nil && q.New != nil {
		if e := j.delete(p.ID); e != nil {
			logf("compte %s non retiré : %v", p.From, e)
		}
	}
	return x.end(err)
}

func (x *wizard) restore(q setupReq) (any, error) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.st.s != nil {
		return nil, bad("L'installation est déjà terminée.")
	}
	if err := x.st.restore(q.Name); err != nil {
		return nil, bad("Sauvegarde non restaurée : " + shortErr(err) + ". Vérifie que le fichier cle.bin d'origine est dans le dossier « data ».")
	}
	return x.end(nil)
}

func (x *wizard) end(err error) (any, error) {
	if err != nil {
		x.st.s = nil
		return nil, bad("Enregistrement impossible : " + shortErr(err) + ".")
	}
	logf("installation terminée")
	close(x.done)
	return nil, nil
}

// Dans Docker, un Jellyfin jamais nommé prend l'identifiant de son conteneur : 12 chiffres hexadécimaux.
var containerID = regexp.MustCompile("^[0-9a-f]{12}$")

// displayName donne le nom à afficher d'après celui de Jellyfin.
func displayName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || containerID.MatchString(name) {
		return "inscriptions"
	}
	return name
}
