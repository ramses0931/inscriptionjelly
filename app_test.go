package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"inscriptions/jfago"
)

// --- faux Jellyfin et faux serveur de mail : aucun vrai serveur n'est contacté

type fakeJF struct {
	mu     sync.Mutex
	n      int
	users  map[string]map[string]any
	pw     map[string]string
	tokens map[string]string
	broken bool // refuse d'appliquer les droits
	srv    *httptest.Server
}

func (f *fakeJF) add(name, pw string, admin bool) string {
	f.n++
	id := fmt.Sprintf("%032x", f.n)
	f.users[id] = map[string]any{"Id": id, "Name": name, "Policy": map[string]any{"IsAdministrator": admin, "IsDisabled": false, "EnableAllFolders": true, "EnabledFolders": []any{}, "BlockedTags": []any{"x"}, "AuthenticationProviderId": "P"}, "Configuration": map[string]any{"SubtitleMode": "Default"}}
	f.pw[id] = pw
	return id
}

func (f *fakeJF) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var in map[string]any
	json.NewDecoder(r.Body).Decode(&in)
	out := func(v any) { json.NewEncoder(w).Encode(v) }
	if r.URL.Path == "/Users/AuthenticateByName" {
		for id, u := range f.users {
			if strings.EqualFold(u["Name"].(string), in["Username"].(string)) && f.pw[id] == in["Pw"] && u["Policy"].(map[string]any)["IsDisabled"] != true {
				t := token()
				f.tokens[t] = id
				out(map[string]any{"User": u, "AccessToken": t})
				return
			}
		}
		w.WriteHeader(401)
		return
	}
	m := regexp.MustCompile(`Token="(\w+)"`).FindStringSubmatch(r.Header.Get("Authorization"))
	if m == nil || f.tokens[m[1]] == "" {
		w.WriteHeader(401)
		return
	}
	if r.URL.Path == "/Sessions/Logout" {
		delete(f.tokens, m[1])
		w.WriteHeader(204)
		return
	}
	if f.users[f.tokens[m[1]]]["Policy"].(map[string]any)["IsAdministrator"] != true {
		w.WriteHeader(403)
		return
	}
	p := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == "GET" && r.URL.Path == "/Users":
		l := []any{}
		for _, u := range f.users {
			l = append(l, u)
		}
		sort.Slice(l, func(i, j int) bool {
			return l[i].(map[string]any)["Name"].(string) < l[j].(map[string]any)["Name"].(string)
		})
		out(l)
	case r.Method == "GET" && p[0] == "DisplayPreferences":
		out(map[string]any{})
	case r.URL.Path == "/Library/VirtualFolders":
		out([]any{map[string]any{"ItemId": "f2", "Name": "Séries"}, map[string]any{"ItemId": "f1", "Name": "Films"}, map[string]any{"ItemId": "f3", "Name": "Playlists", "CollectionType": "playlists"}})
	case r.URL.Path == "/Users/New":
		u := f.users[f.add(in["Name"].(string), in["Password"].(string), false)]
		u["Policy"].(map[string]any)["EnableContentDownloading"] = true // comme Jellyfin
		out(u)
	case r.URL.Path == "/Users/Password":
		f.pw[r.URL.Query().Get("userId")] = in["NewPw"].(string)
		w.WriteHeader(204)
	case r.Method == "DELETE" && len(p) == 2:
		delete(f.users, p[1])
		w.WriteHeader(204)
	case len(p) == 3 && p[2] == "Policy":
		if f.broken {
			w.WriteHeader(500)
			return
		}
		f.users[p[1]]["Policy"] = in
		w.WriteHeader(204)
	default:
		w.WriteHeader(204)
	}
}

type fakeSMTP struct {
	mu    sync.Mutex
	mails []string
	addr  string
	dsn   bool
	cmds  []string
}

func (f *fakeSMTP) all() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.mails...)
}

func newSMTP(t *testing.T) *fakeSMTP {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	f := &fakeSMTP{addr: l.Addr().String()}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				fmt.Fprint(c, "220 x\r\n")
				for {
					s, err := r.ReadString('\n')
					if err != nil {
						return
					}
					f.mu.Lock()
					f.cmds = append(f.cmds, strings.TrimSpace(s))
					dsn := f.dsn
					f.mu.Unlock()
					switch {
					case dsn && strings.HasPrefix(s, "EHLO"):
						fmt.Fprint(c, "250-x\r\n250 DSN\r\n")
					case strings.HasPrefix(s, "DATA"):
						fmt.Fprint(c, "354 x\r\n")
						b := ""
						for {
							s, _ = r.ReadString('\n')
							if s == ".\r\n" || s == "" {
								break
							}
							b += s
						}
						f.mu.Lock()
						f.mails = append(f.mails, b)
						f.mu.Unlock()
						fmt.Fprint(c, "250 x\r\n")
					case strings.HasPrefix(s, "QUIT"):
						return
					default:
						fmt.Fprint(c, "250 x\r\n")
					}
				}
			}()
		}
	}()
	return f
}

func body(m string) string {
	_, m, _ = strings.Cut(m, "\r\n\r\n") // sans les en-têtes, qui ont leur propre codage
	b, err := io.ReadAll(quotedprintable.NewReader(strings.NewReader(m)))
	if err != nil {
		panic(err)
	}
	return string(b)
}

type env_ struct {
	t   *testing.T
	a   *App
	jf  *fakeJF
	sm  *fakeSMTP
	h   http.Handler
	ids map[string]string
}

func setup(t *testing.T) *env_ {
	f := &fakeJF{users: map[string]map[string]any{}, pw: map[string]string{}, tokens: map[string]string{}}
	f.srv = httptest.NewServer(f)
	t.Cleanup(f.srv.Close)
	st, err := openStore(tempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	e := &env_{t: t, jf: f, sm: newSMTP(t), ids: map[string]string{"chef": f.add("chef", "Motdepasse1", true), "robot": f.add("robot", "Technique1", true), "lea": f.add("lea", "Motdepasse2", false), "tom": f.add("tom", "Motdepasse3", false)}}
	s := &State{Version: 1, Users: map[string]*User{}, Messages: map[string]string{}, Secrets: map[string]string{"jellyfin": st.seal("Technique1"), "smtp": st.seal("secret-smtp")},
		Settings: Settings{ServerName: "Essai", PublicURL: "https://i.exemple.fr", SessionMinutes: 30, JellyfinURL: f.srv.URL, JellyfinPublic: "https://j.exemple.fr", JellyfinUser: "robot", SMTPHost: "smtp.exemple.fr", SMTPPort: 465, SMTPEnc: "ssl", FromMail: "admin@exemple.fr", FromName: "Essai", PwMin: 8, PwUpper: 1, PwNumber: 1, Welcome: true, ExpiryMail: true, ReminderDays: 3},
		Profiles: []*Profile{{Name: "Famille", Default: true, Policy: map[string]any{"IsAdministrator": true, "EnableAllFolders": false, "EnabledFolders": []any{"f1"}}}}}
	s.Users[e.ids["lea"]] = &User{Name: "lea", Mail: "lea@exemple.fr", Contact: true}
	s.Users[e.ids["tom"]] = &User{Name: "tom", Mail: "tom@exemple.fr", Contact: true, Admin: true}
	if err = st.init(s); err != nil {
		t.Fatal(err)
	}
	e.a = &App{st: st, jf: newJF(st), auth: newAuth()}
	e.a.mail = &Mailer{st: st, plain: e.sm.addr}
	e.h = e.a.routes()
	return e
}

type cli struct {
	e      *env_
	ip     string
	cookie string
}

func (c *cli) do(method, path string, in any, edit ...func(*http.Request)) (int, map[string]any) {
	b, _ := json.Marshal(in)
	r := httptest.NewRequest(method, "http://i.exemple.fr/api/"+path, strings.NewReader(string(b)))
	r.RemoteAddr = "172.17.0.1:5000"
	r.Header.Set("X-Forwarded-For", "6.6.6.6, "+c.ip)
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("Origin", "https://i.exemple.fr")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("X-Inscriptions", "1")
	if c.cookie != "" {
		r.Header.Set("Cookie", c.cookie)
	}
	for _, f := range edit {
		f(r)
	}
	w := httptest.NewRecorder()
	c.e.h.ServeHTTP(w, r)
	for _, k := range w.Result().Cookies() {
		if !k.HttpOnly || k.SameSite != http.SameSiteStrictMode || k.Value != "" && !k.Secure {
			c.e.t.Error("cookie mal protégé")
		}
		c.cookie = k.Name + "=" + k.Value
	}
	out := map[string]any{}
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func (c *cli) want(code int, method, path string, in any) map[string]any {
	c.e.t.Helper()
	n, o := c.do(method, path, in)
	if n != code {
		c.e.t.Fatalf("%s %s : %d au lieu de %d, %v", method, path, n, code, o)
	}
	return o
}

func (e *env_) login(name, pw, ip string) *cli {
	e.t.Helper()
	c := &cli{e: e, ip: ip}
	c.want(200, "POST", "login", map[string]string{"name": name, "password": pw})
	return c
}

type M = map[string]any

// admin donne « Accès admin » à un compte, sans passer par la page.
func (e *env_) admin(name string) {
	_ = e.a.st.edit(func(s *State) error { s.user(e.ids[name]).Admin = true; return nil })
}

func TestAccess(t *testing.T) {
	e := setup(t)
	anon := &cli{e: e, ip: "9.9.9.1"}
	anon.want(401, "GET", "admin/state", nil)
	e.admin("lea")
	lea := e.login("lea", "Motdepasse2", "9.9.9.2")
	lea.want(200, "GET", "me", nil)
	chef := e.login("chef", "Motdepasse1", "9.9.9.3")
	b, _ := json.Marshal(chef.want(200, "GET", "admin/state", nil))
	if strings.Contains(string(b), "secret-smtp") || strings.Contains(string(b), "Technique1") || strings.Contains(string(b), "secrets") {
		t.Fatal("un secret sort vers la page")
	}
	// autre site, en-tête absent
	if n, _ := chef.do("POST", "logout", M{}, func(r *http.Request) { r.Header.Set("Origin", "https://pirate.fr") }); n != 403 {
		t.Fatal("autre site accepté")
	}
	if n, _ := chef.do("POST", "logout", M{}, func(r *http.Request) { r.Header.Del("X-Inscriptions") }); n != 403 {
		t.Fatal("en-tête absent accepté")
	}
	// un compte avec « Accès admin » a les mêmes droits qu'un administrateur de Jellyfin, mot de passe redemandé compris
	tom := e.login("tom", "Motdepasse3", "9.9.9.4")
	tom.want(200, "POST", "admin/user", M{"id": e.ids["chef"], "do": "label", "value": "Moi"})
	tom.want(428, "POST", "admin/settings", M{"values": M{"footer": "Salut"}})
	tom.want(428, "POST", "admin/user/sensitive", M{"id": e.ids["lea"], "do": "delete"})
	tom.want(403, "POST", "admin/confirm", M{"password": "faux"})
	tom.want(200, "POST", "admin/confirm", M{"password": "Motdepasse3"})
	tom.want(400, "POST", "admin/settings", M{"values": M{"jellyfinURL": "https://pirate.fr"}})
	tom.want(200, "POST", "admin/settings", M{"values": M{"footer": "Salut"}})
	// accès retiré : effet immédiat
	chef.want(200, "POST", "admin/confirm", M{"password": "Motdepasse1"})
	chef.want(200, "POST", "admin/user/sensitive", M{"id": e.ids["tom"], "do": "admin", "on": false})
	tom.want(401, "GET", "admin/state", nil)
	// compte désactivé : session fermée
	chef.want(200, "POST", "admin/user", M{"id": e.ids["lea"], "do": "disable"})
	lea.want(401, "GET", "me", nil)
	chef.want(400, "POST", "admin/user", M{"id": e.ids["robot"], "do": "disable"})
	chef.want(400, "POST", "admin/user/sensitive", M{"id": e.ids["chef"], "do": "delete"})
	chef.want(200, "POST", "logout", M{})
	chef.want(401, "GET", "admin/state", nil)
}

func TestLockout(t *testing.T) {
	e := setup(t)
	bad := &cli{e: e, ip: "8.8.8.1"}
	for i := 0; i < 5; i++ {
		bad.want(403, "POST", "login", M{"name": "chef", "password": "x"})
	}
	bad.want(429, "POST", "login", M{"name": "chef", "password": "Motdepasse1"})
	e.login("chef", "Motdepasse1", "8.8.8.2") // une autre adresse n'est pas gênée
	// attaque répartie : le compte est protégé, mais le vrai utilisateur garde son accès habituel
	for i := 0; i < 20; i++ {
		(&cli{e: e, ip: fmt.Sprintf("7.7.7.%d", i)}).do("POST", "login", M{"name": "chef", "password": "x"})
	}
	(&cli{e: e, ip: "7.7.8.1"}).want(429, "POST", "login", M{"name": "chef", "password": "Motdepasse1"})
	e.login("chef", "Motdepasse1", "8.8.8.2")
	// l'adresse annoncée n'est pas crue si la demande arrive directement d'Internet
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "5.5.5.5:1"
	r.Header.Set("X-Forwarded-For", "1.2.3.4")
	if clientIP(r) != "5.5.5.5" {
		t.Fatal("adresse falsifiable")
	}
	// essais simultanés
	var wg sync.WaitGroup
	var mu sync.Mutex
	tried := 0
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if n, _ := (&cli{e: e, ip: "8.8.8.9"}).do("POST", "login", M{"name": "lea", "password": "x"}); n == 403 {
				mu.Lock()
				tried++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if tried > 5 {
		t.Fatalf("%d essais simultanés acceptés", tried)
	}
}

func TestInviteAndSignup(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.3")
	id := c.want(200, "POST", "admin/invites", M{"label": "Cousins", "life": []int{0, 7, 0, 0}, "account": []int{1, 0, 0, 0}, "max": 2, "userLabel": "Fam"})["id"]
	c.want(200, "POST", "admin/invites/send", M{"id": id, "to": "nina@exemple.fr"})
	m := e.sm.all()
	if len(m) != 1 || !strings.Contains(m[0], "To: <nina@exemple.fr>") {
		t.Fatal("invitation non envoyée")
	}
	code := regexp.MustCompile(`/invite/(\w{32})`).FindStringSubmatch(body(m[0]))[1]
	g := &cli{e: e, ip: "4.4.4.4"}
	if g.want(200, "GET", "invite/"+code, nil)["mail"] != "nina@exemple.fr" {
		t.Fatal("adresse non imposée")
	}
	q := M{"code": code, "name": "Nina", "mail": "autre@pirate.fr", "password": "Motdepasse9"}
	g.want(400, "POST", "signup", M{"code": code, "name": "Nina", "password": "court"})
	g.want(400, "POST", "signup", M{"code": code, "name": "LEA", "password": "Motdepasse9"})
	e.jf.broken = true
	g.want(502, "POST", "signup", q)
	if len(e.jf.users) != 4 {
		t.Fatal("compte incomplet laissé dans Jellyfin")
	}
	e.jf.broken = false
	g.want(200, "POST", "signup", q)
	g.want(404, "POST", "signup", M{"code": code, "name": "Nina2", "password": "Motdepasse9"})
	e.a.bg.Wait()
	var u *User
	var nid string
	e.a.st.view(func(s *State) {
		for k, x := range s.Users {
			if x.Name == "Nina" {
				u, nid = x, k
			}
		}
	})
	if u == nil || u.Mail != "nina@exemple.fr" || u.Label != "Fam" || u.Expiry == nil {
		t.Fatalf("fiche incorrecte %+v", u)
	}
	p := e.jf.users[nid]["Policy"].(map[string]any)
	if p["IsAdministrator"] != false || p["EnableAllFolders"] != false || p["AuthenticationProviderId"] != "P" || len(p["BlockedTags"].([]any)) != 0 {
		t.Fatalf("droits incorrects %v", p)
	}
	if m = e.sm.all(); len(m) != 2 || !strings.Contains(m[1], "nina@exemple.fr") || !strings.Contains(body(m[1]), "https://j.exemple.fr") {
		t.Fatal("bienvenue non envoyée")
	}
	// lien libre, dernière place, 10 inscriptions simultanées
	free := ""
	e.a.st.view(func(s *State) { free = s.Invites[0].Links[0].Code })
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			(&cli{e: e, ip: fmt.Sprintf("4.4.5.%d", i)}).do("POST", "signup", M{"code": free, "name": fmt.Sprintf("x%d", i), "mail": "x@exemple.fr", "password": "Motdepasse9"})
		}()
	}
	wg.Wait()
	e.a.bg.Wait()
	if len(e.jf.users) != 6 {
		t.Fatalf("limite dépassée : %d comptes", len(e.jf.users))
	}
	if n := len(c.want(200, "GET", "admin/state", nil)["invites"].([]any)); n != 0 {
		t.Fatal("invitation utilisée encore affichée")
	}
}

func TestReset(t *testing.T) {
	e := setup(t)
	g := &cli{e: e, ip: "3.3.3.3"}
	g.want(200, "POST", "forgot", M{"name": "inconnu"})
	g.want(200, "POST", "forgot", M{"name": "LEA@exemple.fr"})
	e.a.bg.Wait()
	m := e.sm.all()
	if len(m) != 1 {
		t.Fatalf("%d mails", len(m))
	}
	tok := regexp.MustCompile(`/reinitialiser#(\w+)`).FindStringSubmatch(body(m[0]))[1]
	b, _ := os.ReadFile(filepath.Join(e.a.st.dir, "etat.json"))
	if strings.Contains(string(b), tok) || strings.Contains(string(b), "secret-smtp") {
		t.Fatal("secret en clair sur le disque")
	}
	e.admin("lea")
	old := e.login("lea", "Motdepasse2", "3.3.3.4")
	g.want(400, "POST", "reset", M{"token": tok, "password": "faible"})
	g.want(400, "POST", "reset", M{"token": "faux", "password": "Nouveau123"})
	if g.want(200, "POST", "reset", M{"token": tok, "password": "Nouveau123"})["jellyfin"] != "https://j.exemple.fr" {
		t.Fatal("adresse de Jellyfin absente")
	}
	g.want(400, "POST", "reset", M{"token": tok, "password": "Nouveau456"})
	old.want(401, "GET", "me", nil)
	n := e.login("lea", "Nouveau123", "3.3.3.5")
	n.want(403, "POST", "me/password", M{"current": "faux", "password": "Encore1234"})
	n.want(403, "POST", "me/mail", M{"mail": "autre@exemple.fr", "current": "faux", "contact": true})
	n.want(200, "POST", "me/password", M{"current": "Nouveau123", "password": "Encore1234"})
	n.want(200, "GET", "me", nil)
}

func TestExpiry(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.3")
	past, soon := time.Now().Add(-time.Hour), time.Now().Add(48*time.Hour)
	e.a.st.edit(func(s *State) error {
		s.Users[e.ids["lea"]].Expiry, s.Users[e.ids["tom"]].Expiry = &past, &soon
		s.user(e.ids["chef"]).Expiry = &past
		s.Users[e.ids["tom"]].Admin = false
		return nil
	})
	off := func(n string) bool { return e.jf.users[e.ids[n]]["Policy"].(map[string]any)["IsDisabled"] == true }
	e.a.tick(time.Now())
	e.a.tick(time.Now())
	if !off("lea") || off("tom") || off("chef") {
		t.Fatal("expiration mal appliquée")
	}
	if n := len(e.sm.all()); n != 2 {
		t.Fatalf("%d mails au lieu de 2 (expiré, rappel)", n)
	}
	c.want(200, "POST", "admin/user", M{"id": e.ids["lea"], "do": "enable"})
	e.a.tick(time.Now())
	if off("lea") {
		t.Fatal("compte réactivé puis désactivé aussitôt")
	}
	// annonce : nom inséré, code refusé, prénom piégé sans effet
	e.jf.users[e.ids["lea"]]["Name"] = `<img src=x>`
	e.a.jf.stale()
	e.announce(c, "Été", `<p style="color: red; position: fixed">Salut {username} <script>x</script><a href="javascript:x">ici</a></p>`, "lea")
	h := body(e.sm.all()[2])
	h = h[strings.Index(h, "<!doctype"):] // la version texte n'interprète rien
	if strings.Contains(h, "<script") || strings.Contains(h, "javascript") || strings.Contains(h, "position") || strings.Contains(h, "<img src=x") || !strings.Contains(h, "&lt;img") || !strings.Contains(h, "color: red") {
		t.Fatal(h)
	}
}

// Le compte du profil par défaut garde son accès, même avec une date dépassée enregistrée auparavant.
func TestModelNeverExpires(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.4")
	past := time.Now().Add(-time.Hour)
	e.a.st.edit(func(s *State) error {
		s.Profiles[0].From = "LEA"
		s.Users[e.ids["tom"]].Admin = false
		s.Users[e.ids["lea"]].Expiry, s.Users[e.ids["tom"]].Expiry = &past, &past
		return nil
	})
	off := func(n string) bool { return e.jf.users[e.ids[n]]["Policy"].(map[string]any)["IsDisabled"] == true }
	e.a.tick(time.Now())
	if off("lea") || !off("tom") {
		t.Fatal("seul tom devait expirer")
	}
	if n := len(e.sm.all()); n != 1 {
		t.Fatalf("%d mails au lieu de 1", n)
	}
	for _, x := range c.want(200, "GET", "admin/state", nil)["users"].([]any) {
		if u := x.(map[string]any); u["Name"] == "lea" && u["Expiry"] != nil {
			t.Fatal("une expiration est affichée")
		}
	}
	add := M{"id": e.ids["lea"], "do": "expiry", "add": []int{1, 0, 0, 0}}
	c.want(400, "POST", "admin/user", add)
	c.want(200, "POST", "admin/user", M{"id": e.ids["lea"], "do": "expiry"})
	add["id"] = e.ids["tom"]
	c.want(200, "POST", "admin/user", add)
}

// Chaque nouveau compte reçoit le délai des réglages, sauf durée propre à l'invitation ; jamais un administrateur.
func TestNewAccountExpiry(t *testing.T) {
	old, err := decodeState([]byte(`{"version":1,"users":{},"settings":{"serverName":"x"}}`))
	if err != nil || old.Settings.NewYears != 1 {
		t.Fatal("un ancien fichier doit donner un an", err)
	}
	if zero, _ := decodeState([]byte(`{"version":1,"users":{},"settings":{"newYears":0}}`)); zero.Settings.newExpiry(time.Now(), [4]int{}) != nil {
		t.Fatal("tout à 0 doit rester sans expiration")
	}
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.6")
	set := func(code, y, m, d int) {
		c.want(code, "POST", "admin/settings", M{"values": M{"newYears": y, "newMonths": m, "newDays": d}})
	}
	c.want(200, "POST", "admin/confirm", M{"password": "Motdepasse1"})
	set(400, -1, 0, 0)
	set(400, 51, 0, 0)
	exp := func(name string) (x *time.Time) {
		e.a.st.view(func(s *State) {
			for _, u := range s.Users {
				if u.Name == name {
					x = u.Expiry
				}
			}
		})
		return
	}
	near := func(x *time.Time, want time.Time) bool { return x != nil && x.Sub(want).Abs() < time.Minute }
	add := func(n string) { c.want(200, "POST", "admin/users", M{"name": n, "password": "Motdepasse9"}) }
	set(200, 1, 2, 3)
	add("nina")
	if !near(exp("nina"), time.Now().AddDate(1, 2, 3)) {
		t.Fatal("délai des réglages non appliqué", exp("nina"))
	}
	join := func(n string, own []int) {
		i := c.want(200, "POST", "admin/invites", M{"label": n, "life": []int{0, 1, 0, 0}, "account": own, "max": 1})
		code := ""
		e.a.st.view(func(s *State) {
			for _, x := range s.Invites {
				if x.ID == i["id"] {
					code = x.Links[0].Code
				}
			}
		})
		p := &cli{e: e, ip: "9.9.9.7"}
		if p.want(200, "GET", "invite/"+code, nil)["expiry"] == nil {
			t.Fatal("la page d'inscription n'annonce pas l'expiration")
		}
		p.want(200, "POST", "signup", M{"code": code, "name": n, "mail": n + "@exemple.fr", "password": "Motdepasse9"})
	}
	join("omar", []int{0, 0, 0, 0})
	join("paul", []int{0, 5, 0, 0})
	if !near(exp("omar"), time.Now().AddDate(1, 2, 3)) || !near(exp("paul"), time.Now().AddDate(0, 0, 5)) {
		t.Fatal("invitation", exp("omar"), exp("paul"))
	}
	set(200, 0, 0, 0)
	add("rita")
	if exp("rita") != nil {
		t.Fatal("délai à 0 : pas d'expiration")
	}
	set(200, 1, 0, 0)
	if !near(exp("rita"), time.Now().AddDate(1, 0, 0)) {
		t.Fatal("réglage changé : rita devait recevoir une date", exp("rita"))
	}
	e.a.st.edit(func(s *State) error { s.Profiles[0].From = "sami"; return nil })
	add("sami")
	if exp("sami") != nil {
		t.Fatal("expiration de trop", exp("sami"))
	}
	// un accès admin annule la date arrivée à terme
	past := time.Now().Add(-time.Hour)
	e.a.st.edit(func(s *State) error { s.Users[e.ids["tom"]].Expiry = &past; return nil })
	c.want(400, "POST", "admin/user", M{"id": e.ids["tom"], "do": "expiry", "add": []int{1, 0, 0, 0}})
	e.a.tick(time.Now())
	if e.jf.users[e.ids["tom"]]["Policy"].(map[string]any)["IsDisabled"] == true || exp("tom") != nil {
		t.Fatal("un administrateur a expiré")
	}
}

// L'activité repousse le délai automatique ; une date fixe ne bouge pas.
func TestActivityMovesExpiry(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.8")
	now := time.Now()
	past, seen := now.Add(-time.Hour), now.AddDate(0, 0, -10)
	year := [4]int{12}
	e.a.st.edit(func(s *State) error {
		s.Settings.NewYears = 1
		s.Users[e.ids["tom"]].Admin = false
		*s.Users[e.ids["lea"]] = User{Name: "lea", Mail: "lea@exemple.fr", Contact: true, Expiry: &past, Span: year, Reminded: true}
		s.Users[e.ids["tom"]].Expiry = &past
		return nil
	})
	act := func(n string, t time.Time) {
		e.jf.mu.Lock()
		e.jf.users[e.ids[n]]["LastActivityDate"] = t
		e.jf.mu.Unlock()
		e.a.jf.stale()
	}
	off := func(n string) bool { return e.jf.users[e.ids[n]]["Policy"].(map[string]any)["IsDisabled"] == true }
	get := func(n string) (x User) { e.a.st.view(func(s *State) { x = *s.Users[e.ids[n]] }); return }
	act("lea", seen)
	act("tom", seen)
	shown := func(n string) string {
		for _, x := range c.want(200, "GET", "admin/state", nil)["users"].([]any) {
			if u := x.(map[string]any); u["Name"] == n {
				s, _ := u["Expiry"].(string)
				return s
			}
		}
		return ""
	}
	if d := addSpan(seen, year).Format("2006-01-02"); !strings.HasPrefix(shown("lea"), d) {
		t.Fatal("date affichée", shown("lea"), "au lieu de", d)
	}
	e.a.tick(now)
	e.a.tick(now)
	x := get("lea")
	if off("lea") || !off("tom") || x.Reminded || !x.Expiry.Equal(addSpan(seen, year)) {
		t.Fatal("seul tom devait expirer", x)
	}
	if n := len(e.sm.all()); n != 1 {
		t.Fatalf("%d mails au lieu de 1", n)
	}
	// un an plus tard sans rien : rappel, puis expiration
	end := *x.Expiry
	e.a.tick(end.AddDate(0, 0, -2))
	if n := len(e.sm.all()); n != 2 || off("lea") {
		t.Fatal("rappel attendu", n)
	}
	e.a.tick(end.Add(time.Minute))
	if !off("lea") {
		t.Fatal("un compte inactif doit expirer")
	}
	// prolonger ou choisir une date : elle devient fixe
	c.want(200, "POST", "admin/user", M{"id": e.ids["lea"], "do": "expiry", "add": []int{1, 0, 0, 0}, "fromPrevious": true})
	if x = get("lea"); x.Span != [4]int{} || !x.Expiry.Equal(end.AddDate(0, 1, 0)) {
		t.Fatal("prolongation", x)
	}
	c.want(200, "POST", "admin/user", M{"id": e.ids["lea"], "do": "expiry", "until": now.AddDate(0, 0, 5)})
	if x = get("lea"); x.Span != [4]int{} {
		t.Fatal("date fixe", x)
	}
	// réactivé après expiration : le délai repart d'aujourd'hui
	e.a.st.edit(func(s *State) error {
		s.Users[e.ids["lea"]].Expiry, s.Users[e.ids["lea"]].Span = &past, year
		return nil
	})
	c.want(200, "POST", "admin/user", M{"id": e.ids["lea"], "do": "enable"})
	if x = get("lea"); x.Expiry == nil || x.Expiry.Before(now.AddDate(0, 11, 0)) {
		t.Fatal("réactivation", x)
	}
}

// Les comptes sans date reçoivent le délai automatique, compté depuis leur dernière activité.
func TestAdoptExpiry(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.9")
	now := time.Now()
	ids := map[string]string{"vieux": e.jf.add("vieux", "Motdepasse4", false), "neuf": e.jf.add("neuf", "Motdepasse5", false), "coupe": e.jf.add("coupe", "Motdepasse6", false), "modele": e.jf.add("modele", "Motdepasse7", false)}
	e.jf.users[e.ids["lea"]]["LastActivityDate"] = now.AddDate(0, -2, 0)
	e.jf.users[ids["vieux"]]["LastActivityDate"] = now.AddDate(-3, 0, 0)
	e.jf.users[ids["coupe"]]["Policy"].(map[string]any)["IsDisabled"] = true
	e.a.jf.stale()
	get := func(id string) (x User) {
		e.a.st.view(func(s *State) {
			if s.Users[id] != nil {
				x = *s.Users[id]
			}
		})
		return
	}
	e.a.tick(now)
	if get(e.ids["lea"]).Expiry != nil {
		t.Fatal("délai à 0 : rien à ajouter")
	}
	e.a.st.edit(func(s *State) error { s.Settings.NewYears, s.Profiles[0].From = 1, "modele"; return nil })
	e.a.tick(now)
	near := func(x User, want time.Time) bool { return x.Expiry != nil && x.Expiry.Sub(want).Abs() < time.Minute }
	if x := get(e.ids["lea"]); !near(x, now.AddDate(0, -2, 0).AddDate(1, 0, 0)) || x.Mail != "lea@exemple.fr" {
		t.Fatal("lea", x)
	}
	if off := func(id string) bool { return e.jf.users[id]["Policy"].(map[string]any)["IsDisabled"] == true }; !near(get(ids["neuf"]), now.AddDate(1, 0, 0)) || off(ids["neuf"]) || off(e.ids["lea"]) || !off(ids["vieux"]) || !get(ids["vieux"]).Expired {
		t.Fatal("neuf ou vieux", get(ids["neuf"]).Expiry, get(ids["vieux"]).Expiry)
	}
	for n, id := range map[string]string{"chef": e.ids["chef"], "tom": e.ids["tom"], "robot": e.ids["robot"], "modele": ids["modele"], "coupe": ids["coupe"]} {
		if get(id).Expiry != nil {
			t.Fatal("date de trop :", n)
		}
	}
	if n := len(e.sm.all()); n != 0 {
		t.Fatalf("%d mail(s) envoyé(s)", n)
	}
	// réactivé : le délai repart d'aujourd'hui, le compte n'est pas coupé à nouveau
	c.want(200, "POST", "admin/user", M{"id": ids["vieux"], "do": "enable"})
	e.a.jf.stale()
	e.a.tick(now)
	if e.jf.users[ids["vieux"]]["Policy"].(map[string]any)["IsDisabled"] == true || !near(get(ids["vieux"]), now.AddDate(1, 0, 0)) {
		t.Fatal("réactivé puis coupé", get(ids["vieux"]))
	}
	// délai changé : tous les comptes automatiques suivent, une date choisie à la main reste
	day := func(n int) time.Time { return now.AddDate(0, 0, n) }
	fixed := e.jf.add("fixe", "Motdepasse8", false)
	e.a.st.edit(func(s *State) error {
		x := day(200)
		*s.user(fixed) = User{Name: "fixe", Expiry: &x}
		s.Settings.NewYears, s.Settings.NewMonths = 0, 3
		return nil
	})
	e.a.jf.stale()
	e.a.tick(now)
	if !near(get(e.ids["lea"]), now.AddDate(0, -2, 0).AddDate(0, 3, 0)) || !near(get(ids["neuf"]), now.AddDate(0, 3, 0)) || !near(get(fixed), day(200)) {
		t.Fatal("délai raccourci", get(e.ids["lea"]).Expiry, get(ids["neuf"]).Expiry, get(fixed).Expiry)
	}
	e.a.st.edit(func(s *State) error { s.Settings.NewMonths = 1; return nil })
	e.a.tick(now)
	if e.jf.users[e.ids["lea"]]["Policy"].(map[string]any)["IsDisabled"] != true || e.jf.users[ids["neuf"]]["Policy"].(map[string]any)["IsDisabled"] == true {
		t.Fatal("lea a dépassé un mois et devait être désactivée, pas neuf")
	}
	e.a.st.edit(func(s *State) error { s.Settings.NewMonths = 0; return nil })
	e.a.tick(now)
	if get(ids["neuf"]).Expiry != nil || get(fixed).Expiry == nil {
		t.Fatal("délai à 0")
	}
	e.jf.users[ids["vieux"]]["LastActivityDate"] = now
	e.a.jf.stale()
	e.a.st.edit(func(s *State) error { s.Settings.NewYears = 1; return nil })
	c.want(200, "POST", "admin/user", M{"id": e.ids["lea"], "do": "enable"})
	e.a.jf.stale()
	e.a.tick(now)
	// changement enregistré dans les réglages : dates à jour tout de suite, sauf celles choisies à la main
	c.want(200, "POST", "admin/user", M{"id": ids["neuf"], "do": "expiry", "add": []int{1, 0, 0, 0}, "fromPrevious": true})
	hand := *get(ids["neuf"]).Expiry
	e.jf.users[ids["neuf"]]["LastActivityDate"] = now
	e.a.jf.stale()
	c.want(200, "POST", "admin/confirm", M{"password": "Motdepasse1"})
	c.want(200, "POST", "admin/settings", M{"values": M{"newYears": 2}})
	if x := get(ids["vieux"]); !near(x, now.AddDate(2, 0, 0)) {
		t.Fatal("réglage non appliqué", x.Expiry)
	}
	e.a.tick(now)
	if x := get(ids["neuf"]); !x.Expiry.Equal(hand) || !near(get(fixed), day(200)) {
		t.Fatal("date choisie à la main modifiée", x.Expiry)
	}
	// suppression : le délai repart d'aujourd'hui, pas de la dernière activité (deux mois plus tôt), même après un passage
	c.want(200, "POST", "admin/user", M{"id": e.ids["lea"], "do": "expiry"})
	e.a.tick(now)
	if x := get(e.ids["lea"]); !near(x, now.AddDate(2, 0, 0)) || x.Span != [4]int{24} {
		t.Fatal("suppression : le délai devait repartir d'aujourd'hui", x)
	}
	c.want(200, "POST", "admin/user", M{"id": e.ids["lea"], "do": "expiry", "notify": true, "reason": "motif-essai"})
	if l := e.sm.all(); len(l) == 0 || !strings.Contains(body(l[len(l)-1]), "motif-essai") {
		t.Fatal("le motif manque dans le mail")
	}
	n := len(e.sm.all())
	c.want(200, "POST", "admin/user", M{"id": e.ids["lea"], "do": "expiry", "notify": false})
	if len(e.sm.all()) != n {
		t.Fatal("mail envoyé sans notify")
	}
	c.want(200, "POST", "admin/user", M{"id": ids["modele"], "do": "expiry"})
	if get(ids["modele"]).Expiry != nil {
		t.Fatal("le profil par défaut n'expire jamais")
	}
	// retour à l'automatique : date recalculée, puis à nouveau suivie ; refusé pour un administrateur
	auto := func(code int, id string) {
		c.want(code, "POST", "admin/user", M{"id": id, "do": "expiry", "auto": true})
	}
	auto(200, e.ids["lea"])
	auto(200, fixed)
	auto(400, e.ids["tom"])
	auto(400, ids["modele"])
	if x := get(e.ids["lea"]); !near(x, now.AddDate(2, 0, 0)) || x.Span != [4]int{24} {
		t.Fatal("retour à l'automatique", x)
	}
	if x := get(fixed); !near(x, now.AddDate(2, 0, 0)) {
		t.Fatal("date fixe rendue automatique", x)
	}
	c.want(200, "POST", "admin/settings", M{"values": M{"newYears": 1}})
	if x := get(fixed); !near(x, now.AddDate(1, 0, 0)) {
		t.Fatal("le réglage devait suivre", x)
	}
}

// Délai changé dans les réglages : effet immédiat ; un compte désactivé à la main n'est jamais réactivé.
func TestSettingsReview(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.10")
	now := time.Now()
	seen := now.AddDate(0, -2, 0)
	hand := e.jf.add("main", "Motdepasse4", false) // désactivé à la main, puis sa date passe
	for _, id := range []string{e.ids["lea"], e.ids["tom"], hand} {
		e.jf.users[id]["LastActivityDate"] = seen
	}
	e.a.jf.stale()
	off := func(id string) bool { return e.jf.users[id]["Policy"].(map[string]any)["IsDisabled"] == true }
	get := func(id string) (x User) { e.a.st.view(func(s *State) { x = *s.Users[id] }); return }
	past, far := now.Add(-time.Hour), now.AddDate(0, 0, 300)
	e.a.st.edit(func(s *State) error {
		s.Settings.NewYears, s.Settings.ReminderDays = 1, 0
		*s.user(e.ids["tom"]) = User{Name: "tom", Expiry: &far} // date fixe
		return nil
	})
	e.a.tick(now)
	c.want(200, "POST", "admin/user", M{"id": hand, "do": "disable"})
	e.a.st.edit(func(s *State) error { s.user(hand).Expiry = &past; return nil })
	e.jf.users[hand]["LastActivityDate"] = now.AddDate(-2, 0, 0)
	e.a.jf.stale()
	e.a.tick(now)
	c.want(200, "POST", "admin/confirm", M{"password": "Motdepasse1"})
	set := func(y, m int) string {
		r := c.want(200, "POST", "admin/settings", M{"values": M{"newYears": y, "newMonths": m, "newDays": 0}})
		e.a.bg.Wait()
		s, _ := r["note"].(string)
		return s
	}
	if n := set(0, 1); !off(e.ids["lea"]) || off(e.ids["tom"]) || !off(hand) || !strings.Contains(n, "désactivés, délai dépassé : 1.") {
		t.Fatal("raccourci : seule lea devait être désactivée", n)
	}
	if n := len(e.sm.all()); n != 1 {
		t.Fatalf("%d mails au lieu de 1", n)
	}
	if n := set(1, 0); off(e.ids["lea"]) || !off(hand) || !strings.Contains(n, "réactivés : 1.") {
		t.Fatal("allongé : seule lea devait être réactivée", n)
	}
	if x := get(e.ids["lea"]); x.Expired || x.Cut || x.Expiry.Sub(seen.AddDate(1, 0, 0)).Abs() > time.Minute || !get(e.ids["tom"]).Expiry.Equal(far) {
		t.Fatal("dates", x)
	}
	e.a.jf.stale()
	e.a.tick(now)
	if off(e.ids["lea"]) || !off(hand) {
		t.Fatal("l'état devait rester le même au passage suivant")
	}
	// encore hors délai : reste désactivée, sa date suit ; délai à 0 : réactivée sans date
	set(0, 1)
	c.want(200, "POST", "admin/settings", M{"values": M{"newMonths": 0, "newDays": 10}})
	if x := get(e.ids["lea"]); !off(e.ids["lea"]) || !x.Cut || x.Expiry.Sub(seen.AddDate(0, 0, 10)).Abs() > time.Minute {
		t.Fatal("toujours hors délai", x)
	}
	if set(0, 0); off(e.ids["lea"]) || get(e.ids["lea"]).Expiry != nil || !off(hand) || off(e.ids["tom"]) {
		t.Fatal("délai à 0")
	}
}

func TestBackup(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.3")
	n := c.want(200, "POST", "admin/backups", M{})["name"]
	b, _ := os.ReadFile(filepath.Join(e.a.st.dir, "sauvegardes", n.(string)))
	if strings.Contains(string(b), "exemple.fr") {
		t.Fatal("sauvegarde lisible")
	}
	c.want(200, "POST", "admin/user", M{"id": e.ids["lea"], "do": "label", "value": "Nouveau"})
	c.want(428, "POST", "admin/backups/restore", M{"name": n})
	c.want(200, "POST", "admin/confirm", M{"password": "Motdepasse1"})
	c.want(400, "POST", "admin/backups/restore", M{"name": "../etat.json"})
	c.want(200, "POST", "admin/backups/restore", M{"name": n})
	e.a.st.view(func(s *State) {
		if s.Users[e.ids["lea"]].Label != "" {
			t.Fatal("non restauré")
		}
	})
	if st, err := openStore(e.a.st.dir); err != nil || st.s == nil || st.secret("smtp") != "secret-smtp" {
		t.Fatal("relecture impossible", err)
	}
}

// Une panne de Jellyfin n'est pas un mauvais mot de passe : elle ne doit pas bloquer la personne.
func TestOutageDoesNotBlock(t *testing.T) {
	e := setup(t)
	good := ""
	set := func(u string) {
		e.a.st.edit(func(s *State) error { good, s.Settings.JellyfinURL = s.Settings.JellyfinURL, u; return nil })
	}
	set("http://127.0.0.1:1")
	up := good
	c := &cli{e: e, ip: "8.8.7.1"}
	for i := 0; i < 8; i++ {
		c.want(502, "POST", "login", M{"name": "chef", "password": "Motdepasse1"})
	}
	set(up)
	c.want(200, "POST", "login", M{"name": "chef", "password": "Motdepasse1"})
	// les vrais échecs comptent toujours, même entrecoupés de pannes
	d := &cli{e: e, ip: "8.8.7.2"}
	for i := 0; i < 5; i++ {
		d.want(403, "POST", "login", M{"name": "chef", "password": "x"})
		if i < 4 {
			set("http://127.0.0.1:1")
			d.want(502, "POST", "login", M{"name": "chef", "password": "x"})
			set(up)
		}
	}
	d.want(429, "POST", "login", M{"name": "chef", "password": "Motdepasse1"})
}

// Un nouvel envoi qui échoue ne doit pas rendre inutilisable le lien déjà reçu.
func TestResendFailureKeepsLink(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.3")
	id := c.want(200, "POST", "admin/invites", M{"label": "A", "life": []int{0, 7, 0, 0}, "account": []int{0, 0, 0, 0}, "max": 2})["id"]
	c.want(200, "POST", "admin/invites/send", M{"id": id, "to": "nina@exemple.fr"})
	code := regexp.MustCompile(`/invite/(\w{32})`).FindStringSubmatch(body(e.sm.all()[0]))[1]
	e.a.mail.plain = "127.0.0.1:1" // serveur d'envoi injoignable
	c.want(400, "POST", "admin/invites/send", M{"id": id, "to": "nina@exemple.fr"})
	(&cli{e: e, ip: "4.4.4.4"}).want(200, "GET", "invite/"+code, nil)
	e.a.st.view(func(s *State) {
		if n := len(s.Invites[0].Links); n != 2 {
			t.Fatalf("%d liens", n)
		}
	})
}

// Reprise avec la vraie base, si elle est fournie : BASE_JFA=dossier de données de jfa-go. N'affiche que des comptages.
func TestRealImport(t *testing.T) {
	src := os.Getenv("BASE_JFA")
	if src == "" {
		t.Skip("BASE_JFA absent")
	}
	c, err := readINI(filepath.Join(src, "config.ini"))
	if err != nil {
		t.Fatal(err)
	}
	set, err := importSettings(c)
	if err != nil {
		t.Fatal(err)
	}
	if c["jellyfin.password"] == "" || c["smtp.password"] == "" || set.hello() == "" || !strings.Contains(set.hello(), ".") {
		t.Fatal("réglages incomplets")
	}
	tmp := tempDir(t)
	if err = copyDir(filepath.Join(src, "db"), tmp); err != nil {
		t.Fatal(err)
	}
	d, err := jfago.Read(tmp)
	if err != nil {
		t.Fatal(err)
	}
	l := []JUser{}
	for i, x := range d.Emails {
		if i > 0 { // une fiche sans compte Jellyfin doit être ignorée
			l = append(l, JUser{ID: x.JellyfinID, Name: fmt.Sprintf("compte%d", i)})
		}
	}
	s := &State{Version: 1, Users: map[string]*User{}, Messages: map[string]string{}, Settings: set}
	convert(s, d, l)
	word := regexp.MustCompile(`[\p{L}\d]{3,}`)
	for _, m := range d.Content {
		h := s.Messages[m.Name]
		if h == "" {
			continue
		}
		txt, miss := plainRich(h), 0
		for _, w := range word.FindAllString(regexp.MustCompile(`<[^>]*>|\(https?[^)]*\)|https?://\S+|mailto:|&\w+;`).ReplaceAllString(m.Content, " "), -1) {
			if !strings.Contains(txt, w) {
				miss++
			}
		}
		if miss > 0 {
			t.Errorf("message %s : %d mots perdus", m.Name, miss)
		}
	}
	for _, p := range s.Profiles {
		t.Logf("profil : %d droits, %d réglages, écran d'accueil %v", len(p.Policy), len(p.Configuration), len(p.Display) > 0)
	}
	for _, r := range s.Report[:4] {
		t.Log(r)
	}
}

func TestRichText(t *testing.T) {
	for in, want := range map[string]string{
		"# A\n\n<center>**{username}** ok</center>\n\nfin": `<h1>A</h1><p style="text-align: center"><strong>{username}</strong> ok</p><p>fin</p>`,
		"<center>\n\n**x**\n\ny\n\n</center>":              `<p style="text-align: center"><strong>x</strong></p><p style="text-align: center">y</p>`,
	} {
		if g := markdownHTML(in); strings.ReplaceAll(g, "\n", "") != want {
			t.Errorf("%q\n  donne %s", in, g)
		}
	}
	for in, want := range map[string]string{
		`<p>a</p><p><br></p><p>b</p>`:                                  `<p>a</p><p><br></p><p>b</p>`,
		`bonjour <b onclick="x">toi</b><script>x</script>`:             `<p>bonjour <strong>toi</strong></p>`,
		`<a href="JaVaScript:x">x</a><img src="http://a/b.png">`:       `<p>x</p>`,
		`<div><p>a</p></div>`:                                          `<p>a</p>`,
		`<p style="background-image: url(x); color: rgb(1,2,3)">a</p>`: `<p style="color: rgb(1,2,3)">a</p>`,
	} {
		if g := cleanRich(in); g != want {
			t.Errorf("%q\n  donne %s", in, g)
		}
		if g := cleanRich(cleanRich(in)); g != want {
			t.Errorf("%q change au second passage : %s", in, g)
		}
	}
}

// tempDir : Windows garde parfois un fichier ouvert un instant, l'effacement est donc réessayé.
func tempDir(t *testing.T) string {
	d, err := os.MkdirTemp("", "inscriptions-essai-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for i := 0; i < 40; i++ {
			if err = os.RemoveAll(d); err == nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Error(err)
	})
	return d
}

// Les variables générales sont remplies dans chaque mail et sur chaque page, sans remplacer celles du message.
func TestVarsEverywhere(t *testing.T) {
	c := Settings{ServerName: "Le <serveur>", PublicURL: "https://i.exemple.fr", JellyfinPublic: "https://j.exemple.fr"}
	all := "<p>{serverName} {siteURL} {jellyfinURL} {myAccountURL} {today} {username}</p>"
	g := renderRich(all, c.vars(map[string]string{"username": "Zoé"}))
	for _, w := range []string{"Le &lt;serveur&gt;", `href="https://i.exemple.fr"`, `href="https://j.exemple.fr"`, `href="https://i.exemple.fr/mon-compte"`, time.Now().Format("02/01/2006"), "Zoé"} {
		if !strings.Contains(g, w) {
			t.Errorf("il manque %s dans %s", w, g)
		}
	}
	if strings.Contains(g, "{") {
		t.Errorf("variable non remplie : %s", g)
	}
	if v := c.vars(map[string]string{"address": "a@b.fr", "today": "x"}); v["address"] != "a@b.fr" || v["today"] != "x" {
		t.Error("une variable du message a été remplacée")
	}
}

// Une seule aide, celle de l'administration ; elle ne donne rien de personnel.
func TestHelp(t *testing.T) {
	e := setup(t)
	if g := (&cli{e: e, ip: "9.9.9.7"}).want(200, "GET", "info", nil); g["jellyfin"] != nil || g["helpCard"] != nil {
		t.Fatal(g)
	}
	b, err := web.ReadFile("web/manuel.html")
	if err != nil {
		t.Fatal(err)
	}
	js, _ := web.ReadFile("web/admin.js")
	_, l, _ := strings.Cut(string(js), "const HELP = {")
	l, _, _ = strings.Cut(l, "\n};")
	n := 0
	for _, x := range regexp.MustCompile(`'([a-z -]+)'`).FindAllStringSubmatch(l, -1) { // chaque page de l'administration trouve son aide
		for _, id := range strings.Fields(x[1]) {
			n++
			if !strings.Contains(string(b), `id="`+id+`"`) {
				t.Errorf("aide absente : %s", id)
			}
		}
	}
	if n < 40 {
		t.Fatal(n)
	}
}

// Droits des nouveaux comptes : le compte modèle, un autre compte pour une seule invitation, un compte disparu.
func TestReference(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.3")
	pol := func(id string) map[string]any { return e.jf.users[id]["Policy"].(map[string]any) }
	byName := func(n string) string {
		for id, u := range e.jf.users {
			if u["Name"] == n {
				return id
			}
		}
		return ""
	}
	ref := func() map[string]any {
		r, _ := c.want(200, "GET", "admin/state", nil)["reference"].(map[string]any)
		return r
	}
	life := []int{0, 7, 0, 0}
	n := 0
	join := func(id any) map[string]any {
		t.Helper()
		code := ""
		e.a.st.view(func(s *State) {
			for _, i := range s.Invites {
				if i.ID == id {
					code = i.Links[0].Code
				}
			}
		})
		n++
		name := fmt.Sprintf("nouveau%d", n)
		(&cli{e: e, ip: "9.9.9.8"}).want(200, "POST", "signup", M{"code": code, "name": name, "mail": name + "@exemple.fr", "password": "Motdepasse9"})
		return pol(byName(name))
	}
	invite := func(from string) any {
		t.Helper()
		return c.want(200, "POST", "admin/invites", M{"label": "X", "life": life, "max": 1, "from": from})["id"]
	}
	// aucune référence : aucun compte ne peut être créé
	e.a.st.edit(func(s *State) error { s.Profiles = nil; return nil })
	if ref() != nil {
		t.Fatal("référence inattendue")
	}
	c.want(400, "POST", "admin/invites", M{"label": "X", "life": life, "max": 1})
	c.want(400, "POST", "admin/users", M{"name": "sans", "password": "Motdepasse9"})
	if byName("sans") != "" {
		t.Fatal("compte créé sans droits choisis")
	}
	// compte modèle créé par le programme
	c.want(400, "POST", "admin/reference", M{"user": e.ids["chef"]})
	c.want(400, "POST", "admin/reference", M{"name": "LEA", "folders": []string{"f1"}})
	c.want(400, "POST", "admin/reference", M{"name": "modele", "folders": []string{"inconnu"}})
	c.want(400, "POST", "admin/reference", M{"name": "modele", "folders": []string{"f1"}, "like": e.ids["lea"]}) // pas un administrateur
	c.want(200, "POST", "admin/reference", M{"name": "modele", "folders": []string{"f1"}, "like": e.ids["chef"]})
	m := byName("modele")
	for _, k := range append(readOnly, "IsAdministrator") {
		if pol(m)[k] != false {
			t.Fatal("pas en lecture seule :", k)
		}
	}
	if p := pol(m); p["IsDisabled"] != true || p["EnableContentDownloading"] != false || p["EnableAllFolders"] != false || fmt.Sprint(p["EnabledFolders"]) != "[f1]" {
		t.Fatal("compte modèle", p)
	}
	if r := ref(); r["name"] != "modele" || r["missing"] != false || r["rights"].(map[string]any)["Libraries"] != "Films" {
		t.Fatal("état", r)
	}
	i := invite("")
	if p := join(i); p["IsDisabled"] != false || p["EnableContentDownloading"] != false || fmt.Sprint(p["EnabledFolders"]) != "[f1]" {
		t.Fatal("droits de la référence", p)
	}
	// changé dans Jellyfin après l'invitation : le compte suivant suit
	i = invite("")
	pol(m)["EnabledFolders"] = []any{"f1", "f2"}
	if p := join(i); fmt.Sprint(p["EnabledFolders"]) != "[f1 f2]" {
		t.Fatal("droits non relus", p)
	}
	// un autre compte, pour une seule invitation
	pol(e.ids["lea"])["EnableContentDownloading"] = true
	c.want(400, "POST", "admin/invites", M{"label": "X", "life": life, "max": 1, "from": e.ids["chef"]})
	i = invite(e.ids["lea"])
	st := c.want(200, "GET", "admin/state", nil)["invites"].([]any)[0].(map[string]any)["copy"].(map[string]any)
	if st["from"] != "lea" || st["id"] != e.ids["lea"] || st["policy"] != nil {
		t.Fatal("copie", st)
	}
	c.want(200, "POST", "admin/invites/edit", M{"id": i, "notifyCreate": true}) // les droits ne changent pas
	if p := join(i); p["EnableContentDownloading"] != true || p["IsAdministrator"] != false {
		t.Fatal("droits de lea", p)
	}
	i = invite(e.ids["lea"])
	c.want(200, "POST", "admin/invites/edit", M{"id": i, "from": ""})
	if p := join(i); p["EnableContentDownloading"] != false {
		t.Fatal("retour à la référence", p)
	}
	if ref()["name"] != "modele" {
		t.Fatal("la référence a changé")
	}
	// référence supprimée dans Jellyfin : ses derniers droits connus servent
	pol(m)["EnabledFolders"] = []any{"f2"}
	e.a.jf.stale()
	e.a.keep()
	i = invite("")
	delete(e.jf.users, m)
	e.a.jf.stale()
	if r := ref(); r["missing"] != true || r["name"] != "modele" {
		t.Fatal("suppression non signalée", r)
	}
	if p := join(i); fmt.Sprint(p["EnabledFolders"]) != "[f2]" || p["EnableContentDownloading"] != false {
		t.Fatal("derniers droits connus", p)
	}
	// référence devenue administrateur : sa dernière copie sert, jamais les droits d'administrateur
	c.want(200, "POST", "admin/reference", M{"user": e.ids["lea"]})
	i = invite("")
	pol(e.ids["lea"])["IsAdministrator"] = true
	if p := join(i); p["IsAdministrator"] != false {
		t.Fatal("droits d'administrateur donnés", p)
	}
}

// Les anciens profils sont convertis à la lecture.
func TestOldProfiles(t *testing.T) {
	s, err := decodeState([]byte(`{"version":1,"users":{},"profiles":[{"name":"Amis","from":"tom","policy":{"a":1}},{"name":"Famille","default":true,"from":"lea","policy":{"b":2}}],"invites":[{"id":"1","profile":"Amis"},{"id":"2","profile":"Famille"},{"id":"3","profile":""}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Profiles) != 1 || s.ref().From != "lea" || s.Invites[0].Copy == nil || s.Invites[0].Copy.From != "tom" || s.Invites[1].Copy != nil || s.Invites[2].Copy != nil || s.Invites[0].Profile != "" {
		t.Fatalf("%+v", s)
	}
}

// Droits d'un compte : seul ce qui est demandé change.
func TestRights(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.3")
	pol := func(n string) map[string]any { return e.jf.users[e.ids[n]]["Policy"].(map[string]any) }
	set := func(code int, n string, more M) {
		t.Helper()
		more["id"], more["do"] = e.ids[n], "rights"
		c.want(code, "POST", "admin/user", more)
	}
	pol("lea")["EnableContentDownloading"] = true
	pol("lea")["Autre"] = "intact"
	set(200, "lea", M{"download": false})
	if p := pol("lea"); p["EnableContentDownloading"] != false || p["EnableAllFolders"] != true || p["Autre"] != "intact" {
		t.Fatal(p)
	}
	set(200, "lea", M{"libraries": "some", "folders": []string{"f2", "inconnu"}})
	if p := pol("lea"); p["EnableAllFolders"] != false || fmt.Sprint(p["EnabledFolders"]) != "[f2]" || p["EnableContentDownloading"] != false || p["Autre"] != "intact" {
		t.Fatal(p)
	}
	for _, x := range c.want(200, "GET", "admin/state", nil)["users"].([]any) {
		if u := x.(map[string]any); u["Name"] == "lea" {
			if r := u["Rights"].(map[string]any); r["Libraries"] != "Séries" || r["All"] != false || fmt.Sprint(r["Folders"]) != "[f2]" {
				t.Fatal(r)
			}
		}
	}
	set(200, "lea", M{"libraries": "all"})
	if pol("lea")["EnableAllFolders"] != true {
		t.Fatal(pol("lea"))
	}
	set(400, "lea", M{})
	set(400, "lea", M{"libraries": "some", "folders": []string{}})
	set(400, "lea", M{"libraries": "x"})
	set(400, "chef", M{"download": false})
	set(200, "tom", M{"home": true})
	e.a.st.edit(func(s *State) error { s.Profiles = nil; return nil })
	set(400, "tom", M{"home": true, "download": true})
	if pol("tom")["EnableContentDownloading"] == true {
		t.Fatal("droits changés malgré le refus")
	}
	(&cli{e: e, ip: "9.9.9.7"}).want(401, "POST", "admin/user", M{"id": e.ids["lea"], "do": "rights", "download": true})
}

// Qui peut quoi : personne n'entre sans accès ; un compte avec « Accès admin » atteint tout, réglages compris.
func TestWhoCanDoWhat(t *testing.T) {
	e := setup(t)
	src, err := os.ReadFile("admin.go")
	if err != nil {
		t.Fatal(err)
	}
	l := regexp.MustCompile(`\b(on|sure)\("(GET|POST) /api/(admin/[^"]+)"`).FindAllStringSubmatch(string(src), -1)
	if len(l) < 25 {
		t.Fatal(len(l))
	}
	e.admin("lea")
	tom, lea := e.login("tom", "Motdepasse3", "9.9.9.4"), e.login("lea", "Motdepasse2", "9.9.9.5")
	_ = e.a.st.edit(func(s *State) error { s.user(e.ids["lea"]).Admin = false; return nil })
	tom.want(200, "POST", "admin/confirm", M{"password": "Motdepasse3"})
	for _, x := range l {
		var in any
		if x[2] == "POST" {
			in = M{}
		}
		lea.want(401, x[2], x[3], in)
		if x[3] == "admin/confirm" || x[3] == "admin/backups" { // mot de passe vide ; copie faite plus bas
			continue
		}
		if n, _ := tom.do(x[2], x[3], in); n == 401 || n == 403 || n == 428 {
			t.Error(x[3], n)
		}
	}
	tom.want(200, "POST", "admin/user/sensitive", M{"id": e.ids["lea"], "do": "admin", "on": true})
	tom.want(200, "POST", "admin/user/sensitive", M{"id": e.ids["lea"], "do": "admin", "on": false})
	tom.want(400, "POST", "admin/user/sensitive", M{"id": e.ids["chef"], "do": "admin", "on": false}) // administrateur de Jellyfin : toujours admis
	s := tom.want(200, "GET", "admin/state", nil)
	if set := s["settings"].(map[string]any); set["smtpHost"] != "smtp.exemple.fr" || len(s["messages"].([]any)) == 0 || set["allAdmins"] != nil || set["userPages"] != nil {
		t.Error(set)
	}
	n := tom.want(200, "POST", "admin/backups", M{})["name"]
	tom.want(200, "POST", "admin/settings", M{"values": M{"publicURL": "https://neuf.exemple.fr", "allAdmins": false}}) // ancien réglage ignoré
	e.login("chef", "Motdepasse1", "9.9.9.3").want(200, "GET", "admin/state", nil)
	tom.want(200, "POST", "admin/messages", M{"key": "PasswordReset", "html": "<p>{pin}</p>"})
	tom.want(200, "POST", "admin/backups/restore", M{"name": n})
	if e.a.settings().PublicURL != "https://i.exemple.fr" {
		t.Error("sauvegarde non restaurée")
	}
}

// Simples utilisateurs : ni connexion, ni session restée ouverte ; le mot de passe oublié et les invitations restent.
func TestUsersShutOut(t *testing.T) {
	e := setup(t)
	e.admin("lea")
	lea, tom, chef := e.login("lea", "Motdepasse2", "9.9.9.5"), e.login("tom", "Motdepasse3", "9.9.9.4"), e.login("chef", "Motdepasse1", "9.9.9.3")
	lea.want(200, "GET", "me", nil)
	chef.want(200, "POST", "admin/confirm", M{"password": "Motdepasse1"})
	chef.want(200, "POST", "admin/user/sensitive", M{"id": e.ids["lea"], "do": "admin", "on": false})
	lea.want(401, "GET", "me", nil)
	lea.want(401, "POST", "me/password", M{"current": "Motdepasse2", "password": "Nouveau123"})
	lea.want(401, "GET", "admin/state", nil)
	new := &cli{e: e, ip: "9.9.9.6"}
	new.want(403, "POST", "login", M{"name": "lea", "password": "Motdepasse2"})
	if new.cookie != "" {
		t.Fatal("une session a été ouverte")
	}
	tom.want(200, "GET", "admin/state", nil)
	tom.want(200, "GET", "me", nil)
	chef.want(200, "GET", "me", nil)
	// accès admin retiré : la porte se ferme aussitôt
	chef.want(200, "POST", "admin/user/sensitive", M{"id": e.ids["tom"], "do": "admin", "on": false})
	tom.want(401, "GET", "admin/state", nil)
	new.want(200, "POST", "forgot", M{"name": "lea"})
	e.a.bg.Wait()
	m := e.sm.all()
	if len(m) != 1 {
		t.Fatal(len(m))
	}
	k := regexp.MustCompile(`/reinitialiser#(\w{64})`).FindStringSubmatch(body(m[0]))[1]
	new.want(200, "POST", "reset", M{"token": k, "password": "Nouveau123"})
	new.want(403, "POST", "login", M{"name": "lea", "password": "Nouveau123"})
	id := chef.want(200, "POST", "admin/invites", M{"label": "A", "life": []int{0, 7, 0, 0}, "account": []int{0, 0, 0, 0}, "max": 1})["id"]
	code := ""
	e.a.st.view(func(s *State) {
		for _, i := range s.Invites {
			if i.ID == id {
				code = i.Links[0].Code
			}
		}
	})
	new.want(200, "POST", "signup", M{"code": code, "name": "nina", "mail": "nina@exemple.fr", "password": "Motdepasse8"})
	new.want(403, "POST", "login", M{"name": "nina", "password": "Motdepasse8"})
}
