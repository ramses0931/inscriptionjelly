package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeIMAP struct {
	mu    sync.Mutex
	addr  string
	valid int
	flag  int
	caps  string
	box   map[int]string
	seen  []string
}

func newIMAP(t *testing.T) *fakeIMAP {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	f := &fakeIMAP{addr: l.Addr().String(), valid: 7, caps: " IDLE UIDPLUS", box: map[int]string{}}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go f.serve(c)
		}
	}()
	return f
}

func (f *fakeIMAP) serve(c net.Conn) {
	defer c.Close()
	r := bufio.NewReader(c)
	fmt.Fprint(c, "* OK prêt\r\n")
	for {
		s, err := r.ReadString('\n')
		if err != nil {
			return
		}
		tag, q, _ := strings.Cut(strings.TrimSpace(s), " ")
		f.mu.Lock()
		f.seen = append(f.seen, q)
		switch {
		case q == "AUTHENTICATE PLAIN":
			fmt.Fprint(c, "+ \r\n")
			s, _ = r.ReadString('\n')
			b, _ := base64.StdEncoding.DecodeString(strings.TrimSpace(s))
			if !strings.HasSuffix(string(b), "\x00secret-smtp") {
				fmt.Fprint(c, tag+" NO mot de passe\r\n")
				f.mu.Unlock()
				continue
			}
		case q == "EXAMINE INBOX":
			fmt.Fprintf(c, "* 3 EXISTS\r\n* OK [UIDVALIDITY %d] ok\r\n", f.valid)
		case q == "CAPABILITY":
			fmt.Fprint(c, "* CAPABILITY IMAP4rev1"+f.caps+"\r\n")
		case strings.HasPrefix(q, "UID STORE"):
			fmt.Sscanf(q, "UID STORE %d", &f.flag)
		case strings.HasPrefix(q, "UID EXPUNGE"):
			var n int
			if fmt.Sscanf(q, "UID EXPUNGE %d", &n); n == f.flag {
				delete(f.box, n)
			}
		case strings.HasPrefix(q, "UID SEARCH"):
			fmt.Fprint(c, "* SEARCH")
			for i := 1; i < 50; i++ { // comme un vrai serveur, renvoie toujours le dernier
				if f.box[i] != "" {
					fmt.Fprintf(c, " %d", i)
				}
			}
			fmt.Fprint(c, "\r\n")
		case strings.HasPrefix(q, "UID FETCH"):
			var n int
			fmt.Sscanf(q, "UID FETCH %d", &n)
			fmt.Fprintf(c, "* 1 FETCH (UID %d BODY[]<0> {%d}\r\n%s)\r\n", n, len(f.box[n]), f.box[n])
		}
		f.mu.Unlock()
		fmt.Fprint(c, tag+" OK fait\r\n")
	}
}

func notice(id, action, status, diag string) string {
	return "From: MAILER-DAEMON@x\r\nDate: Sun, 27 Dec 2026 01:00:00 +0100\r\nContent-Type: multipart/report; report-type=delivery-status; boundary=b\r\n\r\n--b\r\n\r\nAction: failed (texte libre)\r\n--b\r\nContent-Type: message/delivery-status\r\n\r\nReporting-MTA: dns; x\r\nOriginal-Envelope-Id: " + id + "\r\n\r\nFinal-Recipient: rfc822; a@b.fr\r\nAction: " + action + "\r\nStatus: " + status + "\r\nDiagnostic-Code: smtp; " + diag + "\r\n    suite\r\n\r\n--b\r\nContent-Type: text/rfc822-headers\r\n\r\nMessage-ID: <" + id + "@exemple.fr>\r\n--b--\r\n"
}

func TestReceipts(t *testing.T) {
	e := setup(t)
	im := newIMAP(t)
	e.a.mail.plainIMAP, e.sm.dsn = im.addr, true
	c := e.login("chef", "Motdepasse1", "9.9.9.3")
	e.a.receipts(true)
	if len(im.seen) != 0 {
		t.Fatal("boîte ouverte sans annonce à suivre")
	}
	// une invitation et un mail de bienvenue ne sont pas suivis
	id := c.want(200, "POST", "admin/invites", M{"label": "A", "life": []int{0, 7, 0, 0}, "account": []int{0, 0, 0, 0}, "max": 2})["id"]
	c.want(200, "POST", "admin/invites/send", M{"id": id, "to": "nina@exemple.fr"})
	if s := strings.Join(e.sm.cmds, "\n"); strings.Contains(s, "NOTIFY") {
		t.Fatal("invitation suivie")
	}
	e.announce(c, "Été", "<p>x</p>", "lea", "tom")
	ids := map[string]string{}
	e.a.st.view(func(s *State) {
		if len(s.Mailings) != 1 || len(s.Mailings[0].To) != 2 {
			t.Fatal("annonce mal regroupée")
		}
		for _, d := range s.Mailings[0].To {
			ids[d.Name] = d.ID
		}
	})
	cmds := strings.Join(e.sm.cmds, "\n")
	if !strings.Contains(cmds, "MAIL FROM:<admin@exemple.fr> RET=HDRS ENVID="+ids["lea"]) || !strings.Contains(cmds, "RCPT TO:<lea@exemple.fr> NOTIFY=SUCCESS,FAILURE,DELAY") || !strings.Contains(e.sm.all()[1], "Message-ID: <"+ids["lea"]+"@exemple.fr>") {
		t.Fatal("avis non demandé\n" + cmds)
	}
	state := func(n string) (string, string) {
		for _, x := range c.want(200, "POST", "admin/mailings", M{})["mailings"].([]any)[0].(M)["to"].([]any) {
			if d := x.(M); d["name"] == n {
				i, _ := d["info"].(string)
				if d["id"] != "" {
					t.Fatal("identifiant de suivi envoyé à la page")
				}
				return d["state"].(string), i
			}
		}
		return "", ""
	}
	put := func(n int, m string) { im.mu.Lock(); im.box[n] = m; im.mu.Unlock() }
	put(1, notice(token(), "failed", "5.1.1", "avis d'un autre mail"))
	put(2, "From: MAILER-DAEMON@x\r\n\r\nsans rapport "+ids["lea"])
	if s, _ := state("lea"); s != "attente" {
		t.Fatal(s)
	}
	put(3, notice(ids["lea"], "relayed", "2.0.0", "250 ok"))
	put(4, notice(ids["tom"], "delayed", "4.4.1", "attente"))
	if s, _ := state("lea"); s != "recu" {
		t.Fatal(s)
	}
	if s, _ := state("tom"); s != "retard" {
		t.Fatal(s)
	}
	put(5, notice(ids["tom"], "failed", "5.1.1", "550 inconnu"))
	put(6, notice(ids["lea"], "delayed", "4.4.1", "trop tard"))
	if s, i := state("tom"); s != "refuse" || !strings.HasPrefix(i, "Adresse inexistante.") || !strings.Contains(i, "550 inconnu suite") {
		t.Fatal(s, i)
	}
	if s, _ := state("lea"); s != "recu" {
		t.Fatal("un retard efface une remise")
	}
	// seuls les avis de nos annonces sont supprimés, chacun lu une fois ; les autres mails restent intacts
	if len(im.box) != 2 || im.box[1] == "" || im.box[2] == "" {
		t.Fatal(im.box)
	}
	all := strings.Join(im.seen, "\n")
	if regexp.MustCompile(`(?im)\b(DELETE|MOVE|COPY|APPEND|CLOSE)\b|^EXPUNGE|(STORE|EXPUNGE) [12]\b`).MatchString(all) || strings.Contains(strings.ReplaceAll(all, "BODY.PEEK[]", ""), "BODY[") || strings.Count(all, "UID FETCH 3 ") != 1 {
		t.Fatal(all)
	}
	// boîte recréée : on relit depuis le début
	im.mu.Lock()
	im.valid, im.box = 8, map[int]string{1: notice(ids["lea"], "failed", "5.2.2", "pleine")}
	im.mu.Unlock()
	if s, i := state("lea"); s != "refuse" || !strings.HasPrefix(i, "Boîte pleine.") {
		t.Fatal(s, i)
	}
	// suppression impossible : l'état est noté, l'erreur s'affiche, et l'avis part à la lecture suivante
	put(2, notice(ids["tom"], "failed", "5.1.1", "x"))
	im.mu.Lock()
	im.caps = ""
	im.mu.Unlock()
	if m := c.want(200, "POST", "admin/mailings", M{})["error"].(string); !strings.Contains(m, "supprimer") || im.box[2] == "" {
		t.Fatal(m)
	}
	im.mu.Lock()
	im.caps = " UIDPLUS"
	im.mu.Unlock()
	if m := c.want(200, "POST", "admin/mailings", M{})["error"].(string); m != "" || len(im.box) != 0 {
		t.Fatal(m, im.box)
	}
	// mot de passe refusé : l'erreur s'affiche, sans secret
	e.a.st.edit(func(s *State) error {
		s.Secrets["smtp"] = e.a.st.seal("autre")
		s.Mailings[0].To[0].State = "attente"
		return nil
	})
	if m := c.want(200, "POST", "admin/mailings", M{})["error"].(string); !strings.Contains(m, "NO mot de passe") {
		t.Fatal(m)
	}
	// sans nouvelles après cinq jours
	e.a.st.edit(func(s *State) error { s.Mailings[0].At = time.Now().Add(-6 * 24 * time.Hour); return nil })
	if s, _ := state("lea"); s != "inconnu" {
		t.Fatal(s)
	}
	(&cli{e: e, ip: "9.9.9.9"}).want(401, "GET", "admin/mailings", nil)
}

// Une annonce à plusieurs personnes part en mails séparés : un destinataire par envoi, sans l'adresse des autres.
func TestAnnounceOneByOne(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.3")
	e.announce(c, "x", "<p>Bonjour {username}</p>", "lea", "tom")
	m := e.sm.all()
	names := []string{"lea", "tom"}
	if len(m) == 2 && strings.Contains(m[0], "To: <tom@") {
		names = []string{"tom", "lea"}
	}
	if len(m) != 2 {
		t.Fatalf("%d mails", len(m))
	}
	for i, n := range names {
		o := names[1-i]
		if !strings.Contains(m[i], "To: <"+n+"@exemple.fr>\r\n") || strings.Contains(m[i], o+"@") || regexp.MustCompile(`(?im)^b?cc:`).MatchString(m[i]) || !strings.Contains(body(m[i]), "Bonjour "+n) {
			t.Fatal(m[i])
		}
	}
	from, to := 0, 0
	for _, x := range e.sm.cmds {
		if strings.HasPrefix(x, "MAIL FROM") {
			from++
		}
		if strings.HasPrefix(x, "RCPT TO") {
			to++
		}
	}
	if from != 2 || to != 2 {
		t.Fatalf("%d envois, %d destinataires", from, to)
	}
}
func TestAnnounceWithoutReceipt(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.3")
	send := func() any {
		e.announce(c, "x", "<p>x</p>", "lea")
		return c.want(200, "GET", "admin/mailings", nil)["mailings"].([]any)[0].(M)["to"].([]any)[0].(M)["state"]
	}
	if s := send(); s != "inconnu" {
		t.Fatal(s)
	}
	e.a.mail.plain = "127.0.0.1:1" // serveur d'envoi injoignable
	if s := send(); s != "echec" {
		t.Fatal(s)
	}
	// changer la boîte de réception redemande son mot de passe
	tom := e.login("tom", "Motdepasse3", "9.9.9.4")
	tom.want(200, "POST", "admin/confirm", M{"password": "Motdepasse3"})
	tom.want(400, "POST", "admin/settings", M{"values": M{"imapHost": "pirate.fr"}}) // mot de passe redemandé
	c.want(200, "POST", "admin/confirm", M{"password": "Motdepasse1"})
	c.want(400, "POST", "admin/settings", M{"values": M{"imapHost": "pirate.fr"}})
}

// announce met en file puis envoie tout, sans attendre les pauses.
func (e *env_) announce(c *cli, sub, html string, names ...string) {
	e.queue(c, sub, html, names...)
	for e.a.sendNext() {
	}
}

func (e *env_) queue(c *cli, sub, html string, names ...string) map[string]any {
	ids := []string{}
	for _, n := range names {
		ids = append(ids, e.ids[n])
	}
	return c.want(200, "POST", "admin/announce", M{"ids": ids, "subject": sub, "html": html})
}

func (e *env_) states() string {
	out := []string{}
	e.a.st.view(func(s *State) {
		for _, m := range s.Mailings {
			for _, d := range m.To {
				out = append(out, d.Name+":"+d.State)
			}
			if m.HTML != "" {
				out = append(out, "texte")
			}
		}
	})
	sort.Strings(out)
	return strings.Join(out, " ")
}

func (e *env_) is(t *testing.T, mails int, want string) {
	t.Helper()
	if got := e.states(); got != want || len(e.sm.all()) != mails {
		t.Fatalf("%d mails, %q au lieu de %d, %q", len(e.sm.all()), got, mails, want)
	}
}

func TestQueue(t *testing.T) {
	e := setup(t)
	e.a.pause = 10 * time.Second
	c := e.login("chef", "Motdepasse1", "9.9.9.3")
	c.want(400, "POST", "admin/announce", M{"ids": []string{e.ids["lea"]}, "subject": " ", "html": "<p>x</p>"})
	c.want(400, "POST", "admin/announce", M{"ids": []string{e.ids["lea"]}, "subject": "x", "html": "<p> </p>"})
	c.want(400, "POST", "admin/announce", M{"ids": []string{"inconnu"}, "subject": "x", "html": "<p>x</p>"})
	(&cli{e: e, ip: "9.9.9.9"}).want(401, "POST", "admin/announce", M{"ids": []string{e.ids["lea"]}, "subject": "x", "html": "<p>x</p>"})
	e.is(t, 0, "")
	// le même compte demandé deux fois ne reçoit qu'un mail
	if r := e.queue(c, "x", "<p>x</p>", "lea", "tom", "lea"); r["queued"] != 2.0 || r["seconds"] != 10.0 {
		t.Fatal(r)
	}
	e.is(t, 0, "lea:file texte tom:file")
	if m := c.want(200, "GET", "admin/mailings", nil)["mailings"].([]any)[0].(M); m["html"] != nil {
		t.Fatal("texte renvoyé à la page")
	}
	// la personne ne veut plus être contactée, ou son compte disparaît, avant son tour
	e.a.st.edit(func(s *State) error { s.Users[e.ids["lea"]].Contact = false; delete(s.Users, e.ids["tom"]); return nil })
	e.a.sendNext()
	e.is(t, 0, "lea:echec tom:echec")
}

func TestQueueStop(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.3")
	e.queue(c, "x", "<p>x</p>", "lea", "tom")
	e.a.sendNext()
	id := ""
	e.a.st.view(func(s *State) { id = s.Mailings[0].ID })
	c.want(400, "POST", "admin/mailings/stop", M{})
	if r := c.want(200, "POST", "admin/mailings/stop", M{"id": id}); r["stopped"] != 1.0 {
		t.Fatal(r)
	}
	if e.a.sendNext() || len(e.sm.all()) != 1 || strings.Count(e.states(), "annule") != 1 || strings.Contains(e.states(), "texte") {
		t.Fatal(e.states())
	}
}

// Coupure pendant un envoi : au redémarrage, les suivants partent et personne ne reçoit deux fois.
func TestQueueRestart(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.3")
	e.queue(c, "x", "<p>x</p>", "lea", "tom")
	e.a.st.edit(func(s *State) error { s.Mailings[0].To[0].State = "attente"; return nil })
	st, err := openStore(e.a.st.dir)
	if err != nil {
		t.Fatal(err)
	}
	e.a.st, e.a.mail.st = st, st
	for e.a.sendNext() {
	}
	if len(e.sm.all()) != 1 || strings.Contains(e.states(), "file") {
		t.Fatal(len(e.sm.all()), e.states())
	}
}

// La file attend la pause entre deux mails, et s'arrête avec le programme.
func TestQueuePause(t *testing.T) {
	e := setup(t)
	e.a.pause = 1500 * time.Millisecond
	c := e.login("chef", "Motdepasse1", "9.9.9.3")
	e.queue(c, "x", "<p>x</p>", "lea", "tom")
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	start := time.Now()
	go e.a.sender(ctx)
	first := time.Duration(0)
	for len(e.sm.all()) < 2 && time.Since(start) < 10*time.Second {
		if first == 0 && len(e.sm.all()) == 1 {
			first = time.Since(start)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if gap := time.Since(start) - first; len(e.sm.all()) != 2 || first == 0 || gap < 1300*time.Millisecond {
		t.Fatal(len(e.sm.all()), first, gap)
	}
}

// Une sauvegarde faite pendant un envoi ne le relance pas une fois restaurée.
func TestQueueRestore(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.3")
	e.queue(c, "x", "<p>x</p>", "lea", "tom")
	n := c.want(200, "POST", "admin/backups", M{})["name"]
	for e.a.sendNext() {
	}
	c.want(200, "POST", "admin/confirm", M{"password": "Motdepasse1"})
	c.want(200, "POST", "admin/backups/restore", M{"name": n})
	if e.a.sendNext() {
		t.Fatal("envoi relancé")
	}
	e.is(t, 2, "lea:annule tom:annule")
}

// Effacer une annonce la retire du journal, mais un avis arrivé ensuite quitte quand même la boîte.
func TestForgetMailings(t *testing.T) {
	e := setup(t)
	im := newIMAP(t)
	e.a.mail.plainIMAP, e.sm.dsn = im.addr, true
	c := e.login("chef", "Motdepasse1", "9.9.9.3")
	count := func() int { return len(c.want(200, "POST", "admin/mailings", M{})["mailings"].([]any)) }
	e.queue(c, "Secret", "<p>x</p>", "lea")
	c.want(400, "POST", "admin/mailings/delete", M{"all": true}) // envoi en cours
	e.a.sendNext()
	e.announce(c, "Deux", "<p>x</p>", "tom")
	var id, d string
	e.a.st.view(func(s *State) { id, d = s.Mailings[1].ID, s.Mailings[1].To[0].ID })
	if r := c.want(200, "POST", "admin/mailings/delete", M{}); r["deleted"] != 0.0 {
		t.Fatal(r)
	}
	if r := c.want(200, "POST", "admin/mailings/delete", M{"id": id}); r["deleted"] != 1.0 || count() != 1 {
		t.Fatal(r)
	}
	b, _ := os.ReadFile(filepath.Join(e.a.st.dir, "etat.json"))
	if len(b) == 0 || strings.Contains(string(b), "Secret") {
		t.Fatal("annonce encore sur le disque")
	}
	im.mu.Lock()
	im.box[1], im.box[2] = notice(d, "failed", "5.1.1", "lea@exemple.fr inconnue"), "From: ami@x\r\n\r\nbonjour"
	im.mu.Unlock()
	if count() != 1 || im.box[1] != "" || im.box[2] == "" {
		t.Fatal(im.box)
	}
	e.a.st.view(func(s *State) {
		if s.Mailings[1].To[0].Info != "" {
			t.Fatal("adresse gardée")
		}
	})
	if c.want(200, "POST", "admin/mailings/delete", M{"all": true}); count() != 0 {
		t.Fatal("journal non vidé")
	}
	(&cli{e: e, ip: "9.9.9.9"}).want(401, "POST", "admin/mailings/delete", M{"all": true})
}

func TestClearActivity(t *testing.T) {
	e := setup(t)
	c, tom := e.login("chef", "Motdepasse1", "9.9.9.3"), e.login("tom", "Motdepasse3", "9.9.9.4")
	e.a.st.edit(func(s *State) error {
		s.Activity = nil
		s.log("Sécurité", "a", "x")
		s.log("Sécurité", "b", "x")
		s.log("Compte activé", "c", "x")
		s.log("Compte désactivé", "d", "x")
		return nil
	})
	id, left := "", func() (n int) { e.a.st.view(func(s *State) { n = len(s.Activity) }); return }
	e.a.st.view(func(s *State) {
		for _, x := range s.Activity {
			if x.Text == "a" {
				id = x.ID
			}
		}
	})
	c.want(400, "POST", "admin/activity/delete", M{})
	c.want(200, "POST", "admin/activity/delete", M{"kind": "Compte activé"})
	c.want(428, "POST", "admin/activity/delete", M{"kind": "Sécurité"})
	c.want(428, "POST", "admin/activity/delete", M{"id": id})
	tom.want(428, "POST", "admin/activity/delete", M{"kind": "Sécurité"})
	if left() != 3 {
		t.Fatal(left())
	}
	c.want(200, "POST", "admin/confirm", M{"password": "Motdepasse1"})
	c.want(200, "POST", "admin/activity/delete", M{"id": id})
	if left() != 2 {
		t.Fatal(left())
	}
	c.want(200, "POST", "admin/activity/delete", M{"kind": "Sécurité"})
	if left() != 1 {
		t.Fatal(left())
	}
}

// Toutes les variables proposées dans une annonce sont remplies, dans le texte, les liens et le sujet.
func TestAnnounceVars(t *testing.T) {
	js, err := os.ReadFile("web/noms.js")
	if err != nil {
		t.Fatal(err)
	}
	keys := append(strings.Fields(regexp.MustCompile(`const VALL = '([^']+)'`).FindStringSubmatch(string(js))[1]), "username", "address")
	html := ""
	for _, k := range keys {
		html += "<p>" + k + "=<strong>{" + k + "}</strong>.</p>"
	}
	e := setup(t)
	e.announce(e.login("chef", "Motdepasse1", "9.9.9.3"), "Du mois", html+`<p><a href="{myAccountURL}">ici</a></p>`, "lea", "tom")
	m := e.sm.all()
	if len(m) != 2 {
		t.Fatalf("%d mails", len(m))
	}
	now, last := monthNames(time.Now())
	for _, x := range m {
		who := "lea"
		if strings.Contains(x, "To: <tom@") {
			who = "tom"
		}
		b := body(x)
		for k, v := range map[string]string{"username": who, "address": who + "@exemple.fr", "serverName": "Essai", "adminMail": "admin@exemple.fr", "today": time.Now().Format("02/01/2006"), "month": now, "lastMonth": last} {
			if !strings.Contains(b, k+"=<strong>"+v+"</strong>.") {
				t.Errorf("%s mal rempli : %s", k, b)
			}
		}
		for _, v := range []string{"https://i.exemple.fr", "https://j.exemple.fr", "https://i.exemple.fr/mon-compte"} {
			if !strings.Contains(b, `href="`+v+`"`) {
				t.Errorf("il manque le lien %s", v)
			}
		}
		if regexp.MustCompile(`\{\w+\}`).MatchString(b) {
			t.Errorf("variable non remplie : %s", b)
		}
	}
}

func TestMonthNames(t *testing.T) {
	for d, want := range map[string][2]string{"2026-01-01": {"Janvier", "Décembre"}, "2026-03-31": {"Mars", "Février"}, "2026-12-28": {"Décembre", "Novembre"}, "2026-08-31": {"Août", "Juillet"}} {
		x, _ := time.Parse("2006-01-02", d)
		if now, last := monthNames(x); now != want[0] || last != want[1] {
			t.Errorf("%s : %s, %s", d, now, last)
		}
	}
}

// L'aperçu est identique au mail reçu, et n'envoie rien.
func TestAnnouncePreview(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.3")
	sub, html := "Nouveautés de {month}", "<p>Bonjour <strong>{username}</strong> ({address}), {lastMonth}</p><script>x</script>"
	code, p := c.do("POST", "admin/announce/preview", M{"id": e.ids["lea"], "subject": sub, "html": html})
	if code != 200 || len(e.sm.all()) != 0 {
		t.Fatal(code, p, len(e.sm.all()))
	}
	now, _ := monthNames(time.Now())
	page := p["html"].(string)
	if p["subject"] != "Nouveautés de "+now || p["mail"] != "lea@exemple.fr" || !strings.Contains(page, "<strong>lea</strong> (lea@exemple.fr)") || strings.Contains(page, "<script") {
		t.Fatal(p)
	}
	e.announce(c, sub, html, "lea")
	if m := e.sm.all(); len(m) != 1 || !strings.Contains(strings.ReplaceAll(body(m[0]), "\r\n", "\n"), strings.ReplaceAll(page, "\r\n", "\n")) {
		t.Fatal("le mail reçu diffère de l'aperçu")
	}
	if code, _ = c.do("POST", "admin/announce/preview", M{"id": "absent", "html": html}); code != 400 {
		t.Fatal(code)
	}
	if code, _ = (&cli{e: e, ip: "9.9.9.8"}).do("POST", "admin/announce/preview", M{"id": e.ids["lea"], "html": html}); code != 401 {
		t.Fatal(code)
	}
}

// L'aperçu d'un message automatique : aucune variable vide ou oubliée, rien d'envoyé ni d'enregistré.
func TestMessagePreview(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.9.3")
	for _, d := range msgDefs {
		code, p := c.do("POST", "admin/messages/preview", M{"key": d.key, "subject": d.subject, "html": d.html + "<p>Essai {address}</p><script>x</script>"})
		if d.subject == "" {
			if code != 400 {
				t.Error(d.key, code)
			}
			continue
		}
		page, _ := p["html"].(string)
		if code != 200 || p["subject"] != d.subject || varRe.MatchString(plainRich(page)) || !strings.Contains(page, "Essai ") || strings.Contains(page, "<script") {
			t.Error(d.key, code, p)
		}
	}
	// même mise en page que le mail réellement envoyé
	code, p := c.do("POST", "admin/messages/preview", M{"key": "UserEnabled", "html": "<p>Salut {serverName}</p>"})
	if code != 200 || p["subject"] != msgOf("UserEnabled").subject {
		t.Fatal(code, p)
	}
	n := len(e.sm.all())
	if n != 0 {
		t.Fatal("un aperçu a envoyé un mail")
	}
	if err := e.a.mail.send("lea@exemple.fr", "x", "<p>Salut {serverName}</p>", nil); err != nil {
		t.Fatal(err)
	}
	if m := e.sm.all(); len(m) != 1 || !strings.Contains(strings.ReplaceAll(body(m[0]), "\r\n", "\n"), strings.ReplaceAll(p["html"].(string), "\r\n", "\n")) {
		t.Fatal("la mise en page diffère du mail reçu")
	}
	if code, _ = (&cli{e: e, ip: "9.9.9.8"}).do("POST", "admin/messages/preview", M{"key": "UserEnabled", "html": "<p>x</p>"}); code != 401 {
		t.Fatal(code)
	}
}

// Le texte d'aperçu passe avant le nom du serveur ; sans lui, c'est le début du message.
func TestAnnounceLead(t *testing.T) {
	c := Settings{ServerName: "MonServeur"}
	for _, x := range [][3]string{
		{"12 films  pour {username} <b>", "<p>Bonjour</p>", "12 films pour Léa &lt;b&gt;"},
		{"", "<h1>Bonjour</h1><p>Voici les films</p>", "Bonjour Voici les films"},
	} {
		lead := leadOf(x[0], x[1], map[string]string{"username": "Léa"})
		_, body, _ := strings.Cut(mailPage(c, lead, x[1]), "<body")
		at := strings.Index(body, x[2])
		if at < 0 || at > strings.Index(body, "MonServeur") {
			t.Errorf("%q : aperçu absent ou après le nom du serveur", x[2])
		}
	}
	if got := leadOf("", "<p>"+strings.Repeat("é", 400)+"</p>", nil); len([]rune(got)) != maxLead {
		t.Errorf("longueur : %d", len([]rune(got)))
	}
	if strings.Contains(mailPage(c, "", "<p>x</p>"), "display: none") {
		t.Error("les mails automatiques ne doivent pas changer")
	}
	if _, err := cleanLead(strings.Repeat("é", maxLead+1)); err == nil {
		t.Error("texte trop long accepté")
	}
}
