package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func newInstall(t *testing.T) (*env_, *wizard, *cli, M) {
	e := setup(t)
	st, err := openStore(tempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	x := newWizard(st)
	x.plain = e.sm.addr
	e.h = x.routes()
	return e, x, &cli{e: e, ip: "9.9.9.1"}, M{"serverName": "Neuf", "publicURL": "https://i.exemple.fr", "jellyfinURL": e.jf.srv.URL, "jellyfinPublic": "https://j.exemple.fr", "jellyfinUser": "robot", "newYears": 2}
}

func TestInstall(t *testing.T) {
	e, x, c, v := newInstall(t)
	c.want(404, "GET", "admin/state", nil)
	c.want(404, "POST", "login", M{"name": "chef", "password": "Motdepasse1"})
	if n, _ := c.do("POST", "installation/debut", M{}, func(r *http.Request) { r.Header.Set("Origin", "https://pirate.fr") }); n != 403 {
		t.Fatal("autre site accepté")
	}
	c.want(200, "POST", "installation/debut", M{})
	c.want(400, "POST", "installation/jellyfin", M{"values": v, "tech": "faux"})
	c.want(400, "POST", "installation/jellyfin", M{"values": M{"jellyfinURL": e.jf.srv.URL, "jellyfinUser": "lea"}, "tech": "Motdepasse2"}) // pas administrateur
	if l := c.want(200, "POST", "installation/jellyfin", M{"values": v, "tech": "Technique1"})["users"].([]any); len(l) != 4 {
		t.Fatal(l)
	}
	c.want(400, "POST", "installation/mail", M{"values": v, "tech": "Technique1", "to": "a@exemple.fr"}) // mails non réglés
	c.want(400, "POST", "installation/fin", M{"values": v, "tech": "Technique1", "model": e.ids["chef"]})
	c.want(400, "POST", "installation/fin", M{"values": v, "tech": "Technique1", "model": "inconnu"})
	c.want(400, "POST", "installation/fin", M{"values": v, "tech": "Technique1"})                             // droits non choisis
	c.want(400, "POST", "installation/fin", M{"values": v, "tech": "Technique1", "new": M{"name": "modele"}}) // aucune bibliothèque
	if x.st.s != nil {
		t.Fatal("installé malgré une erreur")
	}
	c.want(200, "POST", "installation/fin", M{"values": v, "tech": "Technique1", "model": e.ids["lea"]})
	c.want(400, "POST", "installation/fin", M{"values": v, "tech": "Technique1"}) // une seule fois
	c.want(400, "POST", "installation/restaurer", M{"name": "x"})
	s := x.st.s
	if s.Settings.ServerName != "Neuf" || s.Settings.NewYears != 2 || s.Settings.Welcome || len(s.Users) != 4 || len(s.Profiles) != 1 || !s.Profiles[0].Default {
		t.Fatalf("%+v", s.Settings)
	}
	b, _ := os.ReadFile(filepath.Join(x.st.dir, "etat.json"))
	if len(b) == 0 || strings.Contains(string(b), "Technique1") {
		t.Fatal("état absent ou mot de passe en clair")
	}
	// l'application normale prend la suite : plus d'assistant, et l'administrateur entre
	a := &App{st: x.st, jf: newJF(x.st), auth: newAuth()}
	a.mail = &Mailer{st: x.st}
	e.a, e.h = a, a.routes()
	if n, _ := c.do("POST", "installation/debut", M{}); n < 400 {
		t.Fatal("assistant encore ouvert")
	}
	chef := e.login("chef", "Motdepasse1", "9.9.9.3")
	chef.want(200, "GET", "admin/state", nil)
	chef.want(200, "POST", "admin/confirm", M{"password": "Motdepasse1"})
	chef.want(200, "POST", "admin/settings", M{"values": M{"footer": "Salut"}}) // les réglages s'enregistrent sans les mails
}

func TestInstallGuess(t *testing.T) {
	_, _, c, v := newInstall(t)
	for range 20 {
		c.want(400, "POST", "installation/jellyfin", M{"values": v, "tech": "faux"})
	}
	c.want(429, "POST", "installation/jellyfin", M{"values": v, "tech": "Technique1"})
}

func pngOf(w, h int) string {
	var b bytes.Buffer
	png.Encode(&b, image.NewNRGBA(image.Rect(0, 0, w, h)))
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

// Le logo choisi à l'installation puis dans les réglages apparaît sur les pages, jamais dans les mails ; sans logo, aucune image.
func TestLogo(t *testing.T) {
	e, x, c, v := newInstall(t)
	v["smtpHost"], v["fromMail"] = "smtp.exemple.fr", "admin@exemple.fr"
	q := M{"values": v, "tech": "Technique1", "smtp": "secret", "logo": "PHN2Zz4=", "model": e.ids["lea"]}
	c.want(400, "POST", "installation/fin", q) // pas une image
	q["logo"] = pngOf(2000, 10)
	c.want(400, "POST", "installation/fin", q)
	q["logo"] = pngOf(300, 100)
	c.want(200, "POST", "installation/fin", q)
	a := &App{st: x.st, jf: newJF(x.st), auth: newAuth()}
	a.mail = &Mailer{st: x.st, plain: e.sm.addr}
	e.a, e.h = a, a.routes()
	get := func(p string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		return w
	}
	width := func() int {
		i, err := png.DecodeConfig(get("/web/logo.png").Body)
		if err != nil {
			t.Fatal(err)
		}
		return i.Width
	}
	shown := func(on bool) {
		t.Helper()
		for _, p := range []string{"/connexion", "/mon-compte", "/invite/abc", "/reinitialiser", "/mot-de-passe-oublie", "/aide"} {
			if strings.Contains(get(p).Body.String(), "/web/logo.png") != on {
				t.Fatal(p, on)
			}
		}
	}
	shown(true)
	if err := a.mail.send("a@exemple.fr", "Essai", "<p>Bonjour</p>", nil); err != nil {
		t.Fatal(err)
	}
	if m := e.sm.all()[0]; width() != 300 || strings.Contains(m, "image/png") || strings.Contains(m, "cid:") {
		t.Fatal(m)
	}
	chef := e.login("chef", "Motdepasse1", "9.9.9.3")
	chef.want(200, "POST", "admin/confirm", M{"password": "Motdepasse1"})
	chef.want(400, "POST", "admin/settings", M{"logo": "pas une image"})
	chef.want(200, "POST", "admin/settings", M{"values": M{"footer": "Salut"}}) // logo inchangé
	if width() != 300 {
		t.Fatal("logo perdu")
	}
	chef.want(200, "POST", "admin/settings", M{"logo": pngOf(40, 80)})
	if width() != 40 {
		t.Fatal("logo non remplacé")
	}
	chef.want(200, "POST", "admin/settings", M{"logo": "-"})
	shown(false)
	if n := get("/web/logo.png").Code; n != 404 || chef.want(200, "GET", "admin/state", nil)["logo"] != "" {
		t.Fatal(n)
	}
	// fichier logo.png du dossier de données : pris seulement si aucun choix n'a été fait
	raw, _ := base64.StdEncoding.DecodeString(pngOf(77, 20))
	_ = os.WriteFile(filepath.Join(x.st.dir, "logo.png"), raw, 0o600)
	x.st.takeLogo()
	shown(false)
	_ = x.st.edit(func(s *State) error { s.Logo = ""; return nil }) // installation d'avant la 1.3.1
	shown(false)
	x.st.takeLogo()
	shown(true)
	if width() != 77 {
		t.Fatal("logo.png non repris")
	}
	_ = os.WriteFile(filepath.Join(x.st.dir, "logo.png"), []byte("abc"), 0o600)
	_ = x.st.edit(func(s *State) error { s.Logo = ""; return nil })
	x.st.takeLogo()
	shown(false)
}

func TestInstallMail(t *testing.T) {
	e, x, c, v := newInstall(t)
	v["smtpHost"], v["fromMail"], v["smtpUser"] = "smtp.exemple.fr", "admin@exemple.fr", "admin@exemple.fr"
	q := M{"values": v, "tech": "Technique1", "smtp": "secret", "to": "a@exemple.fr", "model": e.ids["lea"]}
	c.want(200, "POST", "installation/mail", q)
	if len(e.sm.all()) != 1 || x.st.s != nil {
		t.Fatal("mail d'essai")
	}
	c.want(200, "POST", "installation/fin", q)
	if s := x.st.s; !s.Settings.Welcome || !s.Settings.ExpiryMail || s.Settings.ReminderDays != 3 || x.st.secret("smtp") != "secret" {
		t.Fatalf("%+v", s.Settings)
	}
}

func TestInstallRestore(t *testing.T) {
	e, x, c, _ := newInstall(t)
	name, err := e.a.st.backup("")
	if err != nil {
		t.Fatal(err)
	}
	name = filepath.Base(name)
	b, _ := os.ReadFile(filepath.Join(e.a.st.dir, "sauvegardes", name))
	os.WriteFile(filepath.Join(x.st.dir, "sauvegardes", name), b, 0o600)
	if l := c.want(200, "POST", "installation/debut", M{})["backups"].([]any); len(l) != 1 {
		t.Fatal(l)
	}
	c.want(400, "POST", "installation/restaurer", M{"name": "../etat.json"})
	c.want(400, "POST", "installation/restaurer", M{"name": name}) // clé d'une autre installation
	if x.st.s != nil {
		t.Fatal("restauré avec une mauvaise clé")
	}
	x.st.key = e.a.st.key
	c.want(200, "POST", "installation/restaurer", M{"name": name})
	if x.st.s.Settings.ServerName != "Essai" || x.st.secret("jellyfin") != "Technique1" {
		t.Fatal("contenu restauré")
	}
}

// Sans données ni config.ini : la page d'installation répond, et l'arrêt demandé est propre.
func TestInstallServed(t *testing.T) {
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	end := make(chan error, 1)
	go func() { end <- run(ctx, tempDir(t), t.TempDir(), addr) }()
	body := ""
	for i := 0; i < 50 && body == ""; i++ {
		time.Sleep(50 * time.Millisecond)
		if r, err := http.Get("http://" + addr + "/connexion"); err == nil {
			b, _ := io.ReadAll(r.Body)
			r.Body.Close()
			body = string(b)
			if r.Header.Get("Content-Security-Policy") == "" {
				t.Error("protections absentes")
			}
		}
	}
	if !strings.Contains(body, "installation.js") {
		t.Fatal(body)
	}
	stop()
	select {
	case err := <-end:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("arrêt trop long")
	}
}

// Jellyfin neuf : l'assistant crée le compte modèle.
func TestInstallCreatesReference(t *testing.T) {
	e, x, c, v := newInstall(t)
	if l := c.want(200, "POST", "installation/jellyfin", M{"values": v, "tech": "Technique1"})["folders"].([]any); len(l) != 2 {
		t.Fatal(l)
	}
	c.want(200, "POST", "installation/fin", M{"values": v, "tech": "Technique1", "new": M{"name": "modele", "folders": []string{"f1", "f2"}}})
	r := x.st.s.ref()
	if r == nil || r.From != "modele" || r.Policy["EnableAllFolders"] != true || r.Policy["EnableContentDownloading"] != false || e.jf.users[r.ID]["Policy"].(map[string]any)["IsDisabled"] != true || x.st.s.Users[r.ID] == nil {
		t.Fatalf("%+v", r)
	}
}

func TestDisplayName(t *testing.T) {
	for in, want := range map[string]string{"": "inscriptions", "  ": "inscriptions", "a3f29c81b7de": "inscriptions", " Mon cinéma ": "Mon cinéma", "Nas": "Nas"} {
		if got := displayName(in); got != want {
			t.Errorf("%q : %q au lieu de %q", in, got, want)
		}
	}
}
