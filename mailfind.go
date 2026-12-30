package main

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/textproto"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Configuration simple des mails : une adresse et un mot de passe suffisent.
// Réglages relevés dans la base publique de Thunderbird et vérifiés par une connexion à chaque serveur le 29/12/2026.

type provider struct {
	Name    string `json:"name"`
	Help    string `json:"help"`    // ce qu'il faut savoir avant de saisir le mot de passe
	Link    string `json:"link"`    // page où créer un mot de passe d'application
	Blocked bool   `json:"blocked"` // envoi impossible avec un mot de passe
	domains string // expression complète, comparée au domaine de l'adresse
	mx      string // fin du serveur qui reçoit les mails d'un domaine personnel
	host    string
	port    int // 465 si vide, avec SSL/TLS ; 587 avec STARTTLS
	imap    string
	local   bool // identifiant : la partie avant @
	app     bool // le mot de passe habituel est refusé
}

const appPw = " refuse ton mot de passe habituel. Crée un « mot de passe d'application » sur son site, puis colle-le ici."

var providers = []provider{
	{Name: "Gmail", domains: `gmail\.com|googlemail\.com`, mx: "google.com|googlemail.com", host: "smtp.gmail.com", imap: "imap.gmail.com", app: true, Link: "https://myaccount.google.com/apppasswords", Help: "Google" + appPw + " La validation en deux étapes doit être activée sur le compte."},
	{Name: "Yahoo", domains: `yahoo\.[a-z.]+|ymail\.com|rocketmail\.com`, mx: "yahoodns.net", host: "smtp.mail.yahoo.com", imap: "imap.mail.yahoo.com", app: true, Link: "https://login.yahoo.com/account/security", Help: "Yahoo" + appPw},
	{Name: "AOL", domains: `aol\.[a-z.]+`, host: "smtp.aol.com", imap: "imap.aol.com", app: true, Link: "https://login.aol.com/account/security", Help: "AOL" + appPw},
	{Name: "iCloud", domains: `icloud\.com|me\.com|mac\.com`, mx: "mail.icloud.com", host: "smtp.mail.me.com", port: 587, imap: "imap.mail.me.com", app: true, Link: "https://account.apple.com", Help: "Apple" + appPw},
	{Name: "Fastmail", domains: `fastmail\.[a-z]+`, mx: "messagingengine.com", host: "smtp.fastmail.com", imap: "imap.fastmail.com", app: true, Link: "https://app.fastmail.com/settings/security", Help: "Fastmail" + appPw},
	{Name: "Outlook", domains: `(outlook|hotmail|live)\.[a-z.]+|msn\.com`, Blocked: true, Help: "Microsoft n'accepte plus l'envoi avec un simple mot de passe depuis une adresse Outlook, Hotmail, Live ou MSN. Utilise une autre adresse, par exemple Gmail ou celle de ton fournisseur d'accès."},
	{Name: "Proton", domains: `proton\.me|protonmail\.[a-z]+|pm\.me`, mx: "protonmail.ch", Blocked: true, Help: "Proton n'accepte pas l'envoi avec un simple mot de passe. Utilise une autre adresse."},
	{Name: "Orange", domains: `orange\.fr|wanadoo\.fr`, host: "smtp.orange.fr", imap: "imap.orange.fr", Help: "Si tu as créé chez Orange un mot de passe dédié aux logiciels de messagerie, c'est lui qu'il faut saisir."},
	{Name: "Free", domains: `free\.fr`, host: "smtp.free.fr", imap: "imap.free.fr", local: true},
	{Name: "SFR", domains: `sfr\.fr|neuf\.fr|cegetel\.net|club-internet\.fr`, host: "smtp.sfr.fr", imap: "imap.sfr.fr"},
	{Name: "Bouygues Telecom", domains: `bbox\.fr`, host: "smtp.bbox.fr", imap: "imap.bbox.fr"},
	{Name: "La Poste", domains: `laposte\.net`, host: "smtp.laposte.net", imap: "imap.laposte.net", local: true},
	{Name: "GMX", domains: `gmx\.[a-z.]+`, host: "mail.gmx.com", imap: "imap.gmx.com", Help: "L'accès POP3 et IMAP doit être activé dans les réglages de ta boîte GMX."},
	{Name: "Mail.com", domains: `mail\.com`, host: "smtp.mail.com", imap: "imap.mail.com"},
	{Name: "Zoho", domains: `zoho\.eu|zohomail\.eu`, mx: "zoho.eu", host: "smtp.zoho.eu", imap: "imap.zoho.eu", Help: "Si la double authentification est activée chez Zoho, il faut un mot de passe d'application."},
	{Name: "Zoho", domains: `zoho\.com|zohomail\.com`, mx: "zoho.com", host: "smtp.zoho.com", imap: "imap.zoho.com", Help: "Si la double authentification est activée chez Zoho, il faut un mot de passe d'application."},
	{Name: "Mailo", domains: `mailo\.(com|fr|eu)|netcourrier\.com`, mx: "mailo.com", host: "mail.mailo.com", imap: "mail.mailo.com"},
	{Name: "Infomaniak", domains: `ik\.me|ikmail\.com|etik\.com`, mx: "infomaniak.ch|infomaniak.com", host: "mail.infomaniak.com", imap: "mail.infomaniak.com", Help: "Saisis le mot de passe de l'adresse mail, pas celui du compte Infomaniak."},
	{Name: "OVH", domains: `ovh\.net`, mx: "ovh.net", host: "ssl0.ovh.net", imap: "ssl0.ovh.net", Help: "Saisis le mot de passe de l'adresse mail, pas celui du compte client OVH."},
	{Name: "Gandi", mx: "gandi.net", host: "mail.gandi.net", imap: "mail.gandi.net"},
	{Name: "IONOS", mx: "1and1.com|1and1.fr|ionos.fr|ionos.com|kundenserver.de", host: "smtp.ionos.fr", imap: "imap.ionos.fr"},
	{Name: "Hostinger", mx: "hostinger.com", host: "smtp.hostinger.com", imap: "imap.hostinger.com"},
	{Name: "Microsoft 365", mx: "mail.protection.outlook.com", host: "smtp.office365.com", port: 587, imap: "outlook.office365.com", Help: "Avec Microsoft 365, l'administrateur doit avoir autorisé l'envoi « SMTP authentifié » pour cette adresse. Sinon, utilise une autre adresse."},
}

// under dit si host est l'un des domaines donnés (séparés par |), ou en fait partie.
func under(host, list string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for d := range strings.SplitSeq(list, "|") {
		if d != "" && (host == d || strings.HasSuffix(host, "."+d)) {
			return true
		}
	}
	return false
}

var ovhPro = regexp.MustCompile(`^(ex|pro)\d*\.mail\.ovh\.net$`)

// providerOf reconnaît le fournisseur d'une adresse : par son domaine, sinon par le serveur qui reçoit ses mails.
func (m *Mailer) providerOf(mail string) *provider {
	_, dom, _ := strings.Cut(strings.ToLower(mail), "@")
	for _, p := range providers {
		if p.domains != "" && regexp.MustCompile(`^(?:`+p.domains+`)$`).MatchString(dom) {
			return &p
		}
	}
	for _, h := range m.mxOf(dom) {
		h = strings.ToLower(strings.TrimSuffix(h, "."))
		for _, p := range providers {
			if under(h, p.mx) {
				if ovhPro.MatchString(h) { // Exchange et Email Pro d'OVH : le même serveur envoie et reçoit
					p.host, p.imap, p.port = h, h, 587
				}
				return &p
			}
		}
	}
	return nil
}

func (m *Mailer) mxOf(dom string) (l []string) {
	if m.mx != nil {
		return m.mx(dom)
	}
	if m.plain != "" { // essais : aucune recherche sur Internet
		return nil
	}
	ctx, end := context.WithTimeout(context.Background(), 6*time.Second)
	defer end()
	r, _ := net.DefaultResolver.LookupMX(ctx, dom)
	for _, x := range r {
		l = append(l, x.Host)
	}
	return l
}

// reach ouvre une connexion chiffrée vers un serveur, sans rien envoyer de secret.
func (m *Mailer) reach(host string, port int, direct bool) bool {
	if m.plain != "" {
		return true
	}
	d := &net.Dialer{Timeout: 7 * time.Second}
	addr := m.addr(host, port)
	if !direct { // STARTTLS : le chiffrement et le certificat sont contrôlés à l'envoi
		c, err := d.Dial("tcp", addr)
		if err == nil {
			c.Close()
		}
		return err == nil
	}
	c, err := tls.DialWithDialer(d, "tcp", addr, m.tls(host))
	if err == nil {
		c.Close()
	}
	return err == nil
}

// find complète c pour cette adresse : serveur, port, chiffrement, identifiant et réception.
// Un mot de passe ne part que vers un fournisseur connu ou vers un serveur du domaine de l'adresse.
func (m *Mailer) find(c *Settings, mail string) (*provider, error) {
	user, dom, _ := strings.Cut(mail, "@")
	p := m.providerOf(mail)
	c.FromMail, c.SMTPUser = mail, mail
	if p != nil {
		if p.Blocked {
			return p, errors.New(p.Help)
		}
		c.SMTPHost, c.SMTPPort, c.SMTPEnc, c.IMAPHost = p.host, 465, "ssl", p.imap
		if p.port == 587 {
			c.SMTPPort, c.SMTPEnc = 587, "starttls"
		}
		if p.local {
			c.SMTPUser = user
		}
		if !m.reach(c.SMTPHost, c.SMTPPort, c.SMTPEnc == "ssl") {
			return p, errors.New("Le serveur d'envoi de " + p.Name + " ne répond pas. Vérifie la connexion à Internet du serveur, et que son pare-feu laisse sortir le port " + strconv.Itoa(c.SMTPPort) + ".")
		}
		return p, nil
	}
	dom = strings.ToLower(dom)
	type try struct {
		host string
		port int
		ok   chan bool
	}
	probe := func(ports ...int) *try {
		l := []*try{}
		for _, port := range ports {
			for _, sub := range []string{"smtp.", "mail.", "imap.", ""} {
				if port != 993 && sub == "imap." || port == 993 && sub == "smtp." {
					continue
				}
				t := &try{sub + dom, port, make(chan bool, 1)}
				l = append(l, t)
				go func() { t.ok <- m.reach(t.host, port, port != 587) }()
			}
		}
		for _, t := range l {
			if <-t.ok {
				return t
			}
		}
		return nil
	}
	t := probe(465, 587)
	if t == nil {
		return nil, errors.New("Aucun serveur d'envoi trouvé pour « " + dom + " ». Ouvre les réglages avancés et recopie les informations données par ton fournisseur de messagerie.")
	}
	c.SMTPHost, c.SMTPPort, c.SMTPEnc, c.IMAPHost = t.host, t.port, "ssl", ""
	if t.port == 587 {
		c.SMTPEnc = "starttls"
	}
	if i := probe(993); i != nil && i.host != t.host {
		c.IMAPHost = i.host
	}
	return nil, nil
}

// whyMail explique un refus du serveur d'envoi avec des mots simples.
func whyMail(p *provider, err error) string {
	name := "Le serveur d'envoi"
	if p != nil {
		name = p.Name
	}
	var t *textproto.Error
	if errors.As(err, &t) && (t.Code == 530 || t.Code == 534 || t.Code == 535) {
		if p != nil && p.app {
			return name + " a refusé ce mot de passe. Il faut un « mot de passe d'application », pas ton mot de passe habituel."
		}
		s := name + " a refusé l'adresse ou le mot de passe. Vérifie-les, puis recommence."
		if p != nil && p.Help != "" {
			s += " " + p.Help
		}
		return s
	}
	if errors.As(err, &t) {
		return name + " a refusé le mail : " + shortErr(err)
	}
	return name + " ne répond pas correctement : " + shortErr(err)
}

// setup trouve les réglages, envoie le mail d'essai et rend les réglages qui ont marché. Rien n'est enregistré ici.
func (m *Mailer) setup(c Settings, mail, pass, to string) (Settings, string, error) {
	mail, to = strings.TrimSpace(mail), strings.TrimSpace(to)
	if !validMail(mail) {
		return c, "", bad("Écris une adresse mail valide.")
	}
	if to = or(to, mail); !validMail(to) {
		return c, "", bad("L'adresse qui doit recevoir l'essai n'est pas valide.")
	}
	if pass == "" {
		return c, "", bad("Écris le mot de passe de cette adresse.")
	}
	_, was, _ := strings.Cut(strings.ToLower(c.FromMail), "@")
	if _, now, _ := strings.Cut(strings.ToLower(mail), "@"); now != was {
		c.Hello = ""
	}
	p, err := m.find(&c, mail)
	if err != nil {
		return c, "", bad(err.Error())
	}
	if t := strings.Join(strings.Fields(pass), ""); p != nil && p.app && len(t) == 16 { // affiché par groupes de quatre
		pass = t
	}
	if c, err = c.merge(json.RawMessage("{}")); err != nil {
		return c, "", bad(err.Error())
	}
	x := *m
	x.st = &Store{key: m.st.key, s: &State{Settings: c, Secrets: map[string]string{"smtp": m.st.seal(pass)}}}
	subject, inner := compose(c, to, "Mail d'essai", essai, nil)
	if _, err = x.deliver(c, to, buildMail(c, to, subject, "", inner, token()), ""); err != nil {
		logf("configuration des mails : %v", err)
		return c, "", bad(strings.TrimSuffix(whyMail(p, err), ".") + ".")
	}
	return c, pass, nil
}

const essai = "<p>Bonjour,</p><p>Si tu lis ce message, l'envoi des mails fonctionne.</p>"

// adminMailSetup : adresse et mot de passe, essai, puis enregistrement seulement si l'essai est parti.
func (a *App) adminMailSetup(m me, w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ Mail, Password, To string }
	if err := read(r, &q); err != nil {
		return nil, err
	}
	n, pass, err := a.mail.setup(a.settings(), q.Mail, q.Password, q.To)
	if err != nil {
		return nil, err
	}
	return map[string]string{"host": n.SMTPHost}, a.st.edit(func(s *State) error {
		c := &s.Settings
		c.FromMail, c.SMTPHost, c.SMTPPort, c.SMTPEnc, c.SMTPUser, c.IMAPHost, c.Hello = n.FromMail, n.SMTPHost, n.SMTPPort, n.SMTPEnc, n.SMTPUser, n.IMAPHost, n.Hello
		s.Secrets["smtp"] = a.st.seal(pass)
		s.log("Sécurité", "Compte mail configuré : "+n.FromMail, "Par l'administrateur "+m.Name)
		return nil
	})
}

// askProvider : ce qu'il faut savoir sur une adresse avant de saisir son mot de passe.
func (m *Mailer) askProvider(mail string) any {
	if mail = strings.TrimSpace(mail); validMail(mail) {
		if p := m.providerOf(mail); p != nil {
			return p
		}
	}
	return provider{}
}
