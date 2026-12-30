package main

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// secureSMTP : serveur chiffré qui n'accepte que ce compte, avec un certificat pour ces noms.
func secureSMTP(t *testing.T, user, pass string, names ...string) (*Mailer, func() []string) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	x := &x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().Add(time.Hour), DNSNames: names, IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, x, x, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	ca, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	l, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var mu sync.Mutex
	var mails []string
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := bufio.NewReader(c)
				line := func() string { s, _ := r.ReadString('\n'); return strings.TrimSpace(s) }
				fmt.Fprint(c, "220 x\r\n")
				for {
					switch s := line(); {
					case s == "", s == "QUIT":
						return
					case strings.HasPrefix(s, "EHLO"):
						fmt.Fprint(c, "250-x\r\n250 AUTH LOGIN\r\n")
					case s == "AUTH LOGIN":
						fmt.Fprint(c, "334 VXNlcg==\r\n")
						u, _ := base64.StdEncoding.DecodeString(line())
						fmt.Fprint(c, "334 UGFzcw==\r\n")
						p, _ := base64.StdEncoding.DecodeString(line())
						if string(u) != user || string(p) != pass {
							fmt.Fprint(c, "535 non\r\n")
							return
						}
						fmt.Fprint(c, "235 oui\r\n")
					case s == "DATA":
						fmt.Fprint(c, "354 x\r\n")
						b := ""
						for s := line(); s != "."; s = line() {
							b += s + "\n"
						}
						mu.Lock()
						mails = append(mails, b)
						mu.Unlock()
						fmt.Fprint(c, "250 x\r\n")
					default:
						fmt.Fprint(c, "250 x\r\n")
					}
				}
			}()
		}
	}()
	return &Mailer{roots: pool, to: l.Addr().String(), mx: func(string) []string { return nil }}, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string{}, mails...) }
}

func TestProviders(t *testing.T) {
	m := &Mailer{mx: func(d string) []string {
		return map[string][]string{"famille.fr": {"mx1.mail.ovh.net."}, "pro.fr": {"ex5.mail.ovh.net."}, "assoc.fr": {"aspmx.l.google.com."}, "piege.fr": {"mechantgoogle.com."}, "boite.fr": {"boite-fr.mail.protection.outlook.com."}}[d]
	}}
	for mail, want := range map[string]string{
		"a@gmail.com": "Gmail smtp.gmail.com", "a@yahoo.co.uk": "Yahoo smtp.mail.yahoo.com", "a@Hotmail.fr": "Outlook ", "a@live.fr": "Outlook ", "a@wanadoo.fr": "Orange smtp.orange.fr",
		"a@famille.fr": "OVH ssl0.ovh.net", "a@pro.fr": "OVH ex5.mail.ovh.net", "a@assoc.fr": "Gmail smtp.gmail.com", "a@boite.fr": "Microsoft 365 smtp.office365.com",
		"a@piege.fr": "", "a@gmail.com.pirate.fr": "", "a@xgmail.com": "", "a@inconnu.fr": "",
	} {
		got := ""
		if p := m.providerOf(mail); p != nil {
			got = p.Name + " " + p.host
		}
		if got != want {
			t.Errorf("%s : %q au lieu de %q", mail, got, want)
		}
	}
	for _, p := range providers {
		if !p.Blocked && (p.host == "" || p.imap == "") || p.app && p.Link == "" {
			t.Errorf("fournisseur incomplet : %+v", p)
		}
	}
}

func TestMailSetup(t *testing.T) {
	e := setup(t)
	c := e.login("chef", "Motdepasse1", "9.9.8.1")
	c.want(200, "POST", "admin/confirm", M{"password": "Motdepasse1"})
	set := func() Settings { return e.a.settings() }
	use := func(m *Mailer) { m.st = e.a.st; e.a.mail = m }
	fail := func(mail, pass, say string) {
		t.Helper()
		old := set()
		r := c.want(400, "POST", "admin/mail-setup", M{"mail": mail, "password": pass})
		if !strings.Contains(fmt.Sprint(r), say) {
			t.Fatal(r)
		}
		if n := set(); n.FromMail != old.FromMail || n.SMTPHost != old.SMTPHost {
			t.Fatal("enregistré malgré l'échec")
		}
	}
	// Gmail : mot de passe d'application, collé avec ses espaces
	m, got := secureSMTP(t, "robot.essai@gmail.com", "abcdefghijklmnop", "smtp.gmail.com")
	use(m)
	fail("robot.essai@gmail.com", "habituel", "mot de passe d'application")
	fail("x@hotmail.fr", "habituel", "Microsoft")
	fail("pas une adresse", "x", "adresse mail valide")
	fail("robot.essai@gmail.com", "", "mot de passe")
	if len(got()) != 0 {
		t.Fatal("mail parti")
	}
	e.a.st.edit(func(s *State) error { s.Settings.Hello = "ancien.fr"; s.Settings.FromName = "Garde"; return nil })
	c.want(200, "POST", "admin/mail-setup", M{"mail": " robot.essai@gmail.com ", "password": "abcd efgh ijkl mnop", "to": "moi@exemple.fr"})
	if n := set(); n.FromMail != "robot.essai@gmail.com" || n.SMTPHost != "smtp.gmail.com" || n.SMTPPort != 465 || n.SMTPEnc != "ssl" || n.IMAPHost != "imap.gmail.com" || n.Hello != "" || n.FromName != "Garde" || e.a.st.secret("smtp") != "abcdefghijklmnop" {
		t.Fatalf("%+v", n)
	}
	if l := got(); len(l) != 1 || !strings.Contains(l[0], "moi@exemple.fr") {
		t.Fatal(l)
	}
	// identifiant sans le domaine
	m, _ = secureSMTP(t, "jean", "secret", "smtp.laposte.net")
	use(m)
	c.want(200, "POST", "admin/mail-setup", M{"mail": "jean@laposte.net", "password": "secret"})
	if n := set(); n.SMTPUser != "jean" {
		t.Fatal(n.SMTPUser)
	}
	// domaine inconnu : seuls les serveurs de ce domaine sont essayés, avec un certificat valable
	m, _ = secureSMTP(t, "a@maison.fr", "secret", "mail.maison.fr", "imap.maison.fr")
	use(m)
	c.want(200, "POST", "admin/mail-setup", M{"mail": "a@maison.fr", "password": "secret"})
	if n := set(); n.SMTPHost != "mail.maison.fr" || n.SMTPPort != 465 {
		t.Fatalf("%+v", n)
	}
	m.to = "127.0.0.1:1"
	fail("a@ailleurs.fr", "secret", "Aucun serveur")
	fail("a@orange.fr", "secret", "ne répond pas")
	if r := c.want(200, "POST", "admin/mail-provider", M{"mail": "a@gmail.com"}); r["name"] != "Gmail" || r["link"] == "" {
		t.Fatal(r)
	}
	if r := c.want(200, "POST", "admin/mail-provider", M{"mail": "a@"}); r["name"] != "" {
		t.Fatal(r)
	}
	(&cli{e: e, ip: "9.9.8.2"}).want(401, "POST", "admin/mail-setup", M{"mail": "a@gmail.com", "password": "x"})
	(&cli{e: e, ip: "9.9.8.2"}).want(401, "POST", "admin/mail-provider", M{"mail": "a@gmail.com"})
}

func TestInstallMailSetup(t *testing.T) {
	e, _, c, v := newInstall(t)
	c.want(400, "POST", "installation/mail-simple", M{"values": v, "mail": "a@outlook.com", "smtp": "x"})
	r := c.want(200, "POST", "installation/mail-simple", M{"values": v, "mail": "a@orange.fr", "smtp": "secret", "to": "b@exemple.fr"})
	if r["smtpHost"] != "smtp.orange.fr" || r["smtpUser"] != "a@orange.fr" || r["imapHost"] != "imap.orange.fr" || r["smtp"] != "secret" || len(e.sm.all()) != 1 {
		t.Fatal(r)
	}
	if r := c.want(200, "POST", "installation/fournisseur", M{"mail": "a@icloud.com"}); r["name"] != "iCloud" {
		t.Fatal(r)
	}
}

// starttlsSMTP : serveur en clair qui propose ou non STARTTLS. Rend tout ce qu'il a reçu hors chiffrement.
func starttlsSMTP(t *testing.T, offer bool, cert tls.Certificate) (string, func() string) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var mu sync.Mutex
	clear := ""
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r, safe := bufio.NewReader(c), false
				fmt.Fprint(c, "220 x\r\n")
				for {
					s, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if !safe {
						mu.Lock()
						clear += s
						mu.Unlock()
					}
					switch s = strings.TrimSpace(s); {
					case strings.HasPrefix(s, "EHLO") && offer && !safe:
						fmt.Fprint(c, "250-x\r\n250 STARTTLS\r\n")
					case strings.HasPrefix(s, "EHLO"):
						fmt.Fprint(c, "250-x\r\n250 AUTH LOGIN\r\n")
					case s == "STARTTLS" && !offer:
						fmt.Fprint(c, "502 non\r\n")
					case s == "STARTTLS":
						fmt.Fprint(c, "220 x\r\n")
						c = tls.Server(c, &tls.Config{Certificates: []tls.Certificate{cert}})
						r, safe = bufio.NewReader(c), true
					case s == "AUTH LOGIN":
						fmt.Fprint(c, "334 VXNlcg==\r\n")
						r.ReadString('\n')
						fmt.Fprint(c, "334 VXNlcg==\r\n")
						r.ReadString('\n')
						fmt.Fprint(c, "235 oui\r\n")
					case s == "DATA":
						fmt.Fprint(c, "354 x\r\n")
						for s, _ := r.ReadString('\n'); s != ".\r\n" && s != ""; s, _ = r.ReadString('\n') {
						}
						fmt.Fprint(c, "250 x\r\n")
					default:
						fmt.Fprint(c, "250 x\r\n")
					}
				}
			}()
		}
	}()
	return l.Addr().String(), func() string { mu.Lock(); defer mu.Unlock(); return clear }
}

// Le mot de passe ne part jamais en clair, ni vers un serveur dont le certificat n'est pas valable.
func TestMailSecure(t *testing.T) {
	st := &Store{key: make([]byte, 32), s: &State{}}
	pass := "tres-secret"
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	x := &x509.Certificate{SerialNumber: big.NewInt(2), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{"smtp.mail.me.com"}, IsCA: true, BasicConstraintsValid: true}
	der, _ := x509.CreateCertificate(rand.Reader, x, x, &key.PublicKey, key)
	ca, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	cert := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	base, err := setupSettings([]byte(`{"publicURL":"http://a.fr","jellyfinURL":"http://a.fr","jellyfinPublic":"http://a.fr","jellyfinUser":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []struct {
		name  string
		offer bool
		roots *x509.CertPool
		ok    bool
	}{{"STARTTLS valable", true, pool, true}, {"STARTTLS refusé", false, pool, false}, {"certificat inconnu", true, x509.NewCertPool(), false}} {
		addr, clear := starttlsSMTP(t, k.offer, cert)
		m := &Mailer{st: st, to: addr, roots: k.roots, mx: func(string) []string { return nil }}
		_, _, err := m.setup(base, "a@icloud.com", pass, "")
		if (err == nil) != k.ok {
			t.Errorf("%s : %v", k.name, err)
		}
		if c := clear(); strings.Contains(c, "AUTH") || strings.Contains(c, base64.StdEncoding.EncodeToString([]byte(pass))) || strings.Contains(c, "MAIL FROM") {
			t.Errorf("%s : envoyé en clair : %s", k.name, c)
		}
	}
	// SSL/TLS : certificat d'un autre nom
	m, got := secureSMTP(t, "a@gmail.com", pass, "autre.exemple.fr")
	m.st = st
	if _, _, err := m.setup(base, "a@gmail.com", pass, ""); err == nil || len(got()) != 0 {
		t.Error("certificat d'un autre nom accepté")
	}
}
