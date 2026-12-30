package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"html"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Mailer struct {
	st        *Store
	plain     string // adresse d'un faux serveur, pour les essais seulement
	plainIMAP string
	// Pour les tests : serveurs d'un domaine, autorité de certification et adresse de connexion.
	mx    func(string) []string
	roots *x509.CertPool
	to    string
}

func (m *Mailer) tls(host string) *tls.Config {
	return &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12, RootCAs: m.roots}
}

func (m *Mailer) addr(host string, port int) string {
	return or(m.to, net.JoinHostPort(host, strconv.Itoa(port)))
}

// send envoie un message mis en forme. vars remplace les informations entre accolades.
func (m *Mailer) send(to, subject, body string, vars map[string]string) error {
	_, err := m.sendTracked(to, subject, body, "", vars, "")
	return err
}

// sendTracked : annonce, avec son texte d'aperçu. Avec un identifiant, un avis de remise est demandé. Répond si le serveur d'envoi sait le faire.
func (m *Mailer) sendTracked(to, subject, body, lead string, vars map[string]string, id string) (bool, error) {
	var c Settings
	m.st.view(func(s *State) { c = s.Settings })
	if c.SMTPHost == "" {
		return false, errors.New("L'envoi des mails n'est pas encore réglé : voir Réglages > Envoi des mails.")
	}
	to = strings.TrimSpace(to)
	if to == "" {
		return false, errors.New("Ce compte n'a pas d'adresse mail.")
	}
	if !validMail(to) {
		return false, errors.New("L'adresse mail n'est pas valide.")
	}
	subject, inner := compose(c, to, subject, body, vars)
	if id != "" {
		lead = leadOf(lead, inner, c.vars(vars))
	}
	msg := buildMail(c, to, subject, lead, inner, or(id, token()))
	asked, err := m.deliver(c, to, msg, id)
	if err != nil {
		logf("envoi de mail : %v", err)
		return false, fmt.Errorf("Le serveur d'envoi a refusé le mail ou ne répond pas (%s).", shortErr(err))
	}
	return asked, nil
}

// compose remplit les variables : l'envoi et l'aperçu passent tous les deux par ici.
func compose(c Settings, to, subject, body string, vars map[string]string) (string, string) {
	vars = c.vars(vars)
	if _, ok := vars["address"]; !ok {
		vars["address"] = to
	}
	return strings.Join(strings.Fields(fill(subject, vars)), " "), renderRich(body, vars)
}

const maxLead = 150 // les messageries en montrent rarement plus

// leadOf donne le texte affiché sous le sujet dans la boîte de réception : celui choisi, sinon le début du message.
func leadOf(lead, inner string, vars map[string]string) string {
	if lead = strings.Join(strings.Fields(fill(lead, vars)), " "); lead != "" {
		return lead
	}
	lead = strings.Join(strings.Fields(plainRich(inner)), " ")
	if r := []rune(lead); len(r) > maxLead {
		lead = strings.TrimSpace(string(r[:maxLead-1])) + "…"
	}
	return lead
}

func shortErr(err error) string {
	t := strings.Join(strings.Fields(err.Error()), " ")
	if r := []rune(t); len(r) > 160 {
		t = string(r[:160])
	}
	return t
}

func (m *Mailer) deliver(c Settings, to string, msg []byte, id string) (asked bool, err error) {
	addr := m.addr(c.SMTPHost, c.SMTPPort)
	d := net.Dialer{Timeout: 15 * time.Second}
	cfg := m.tls(c.SMTPHost)
	var conn net.Conn
	switch {
	case m.plain != "":
		conn, err = d.Dial("tcp", m.plain)
	case c.SMTPEnc == "ssl":
		conn, err = tls.DialWithDialer(&d, "tcp", addr, cfg)
	default:
		conn, err = d.Dial("tcp", addr)
	}
	if err != nil {
		return false, err
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(40 * time.Second))
	k, err := smtp.NewClient(conn, c.SMTPHost)
	if err != nil {
		return false, err
	}
	if err = k.Hello(c.hello()); err != nil {
		return false, err
	}
	if m.plain == "" {
		if c.SMTPEnc != "ssl" {
			if err = k.StartTLS(cfg); err != nil {
				return false, err
			}
		}
		if err = k.Auth(&loginAuth{user: c.SMTPUser, pass: m.st.secret("smtp")}); err != nil {
			return false, err
		}
	}
	if asked, _ = k.Extension("DSN"); asked && id != "" { // adresses déjà contrôlées : ni espace, ni chevron, ni retour à la ligne
		if err = smtpCmd(k, "MAIL FROM:<%s> RET=HDRS ENVID=%s", c.FromMail, id); err == nil {
			err = smtpCmd(k, "RCPT TO:<%s> NOTIFY=SUCCESS,FAILURE,DELAY", to)
		}
	} else if err = k.Mail(c.FromMail); err == nil {
		err = k.Rcpt(to)
	}
	if err != nil {
		return false, err
	}
	w, err := k.Data()
	if err != nil {
		return false, err
	}
	if _, err = w.Write(msg); err != nil {
		return false, err
	}
	if err = w.Close(); err != nil {
		return false, err
	}
	k.Quit() // le message est déjà accepté : une coupure ici est sans effet
	return asked, nil
}

func smtpCmd(k *smtp.Client, f string, v ...any) error {
	n, err := k.Text.Cmd(f, v...)
	if err != nil {
		return err
	}
	k.Text.StartResponse(n)
	defer k.Text.EndResponse(n)
	_, _, err = k.Text.ReadResponse(25)
	return err
}

type loginAuth struct {
	user, pass string
	step       int
}

func (a *loginAuth) Start(s *smtp.ServerInfo) (string, []byte, error) {
	if !s.TLS {
		return "", nil, errors.New("connexion non chiffrée")
	}
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(_ []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	switch a.step {
	case 1:
		return []byte(a.user), nil
	case 2:
		return []byte(a.pass), nil
	}
	return nil, errors.New("échange inattendu")
}

func buildMail(c Settings, to, subject, lead, inner, id string) []byte {
	var b bytes.Buffer
	_, dom, _ := strings.Cut(c.FromMail, "@")
	bd := "b" + token()
	subject = strings.Join(strings.Fields(subject), " ")
	from := c.FromMail
	if c.FromName != "" {
		from = mime.QEncoding.Encode("utf-8", c.FromName)
		if from == c.FromName {
			from = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(from) + `"`
		}
		from += " <" + c.FromMail + ">"
	}
	h := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	h("From", from)
	h("To", "<"+to+">")
	h("Subject", mime.QEncoding.Encode("utf-8", subject))
	h("Date", time.Now().Format(time.RFC1123Z))
	h("Message-ID", "<"+id+"@"+dom+">")
	h("Auto-Submitted", "auto-generated")
	h("MIME-Version", "1.0")
	h("Content-Type", `multipart/alternative; boundary="`+bd+`"`)
	foot := ""
	if c.Footer != "" {
		foot = "\n\n" + c.Footer
	}
	for _, p := range [][2]string{{"plain", plainRich(inner) + foot + "\n"}, {"html", mailPage(c, lead, inner)}} {
		b.WriteString("\r\n--" + bd + "\r\nContent-Type: text/" + p[0] + "; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n")
		q := quotedprintable.NewWriter(&b)
		q.Write([]byte(p[1]))
		q.Close()
	}
	b.WriteString("\r\n--" + bd + "--\r\n")
	return b.Bytes()
}

var blockOpen = regexp.MustCompile(`<(p|h1|h2|h3|ul|ol)(?: style="([^"]*)")?>`)

// mailPage : tableaux et bgcolor, seuls fonds pleins fiables dans Outlook. Gris autour, bloc noir d'un seul tenant.
// lead, invisible dans le mail ouvert, passe avant le nom du serveur dans la boîte de réception.
func mailPage(c Settings, lead, inner string) string {
	const font, grey, black = "font-family: 'Segoe UI', Arial, sans-serif;", "#262626", "#101010"
	size := map[string]string{"h1": "font-size: 28px; line-height: 1.2; ", "h2": "font-size: 23px; line-height: 1.2; ", "h3": "font-size: 19px; line-height: 1.2; "}
	inner = blockOpen.ReplaceAllStringFunc(inner, func(t string) string {
		m := blockOpen.FindStringSubmatch(t)
		gap, pad := "16", ""
		if m[1][0] == 'h' {
			gap = "12"
		}
		if m[1][1:] == "l" {
			pad = "padding-left: 28px; "
		}
		return `<` + m[1] + ` style="margin: 0 0 ` + gap + `px; ` + pad + size[m[1]] + m[2] + `">`
	})
	inner = strings.ReplaceAll(inner, "<a href=", `<a style="color: #9bd8ff; word-break: break-word; overflow-wrap: anywhere" href=`)
	row := func(bg, pad, css, h string) string {
		return `<tr><td bgcolor="` + bg + `" style="background-color: ` + bg + `; padding: ` + pad + `; ` + font + ` ` + css + `">` + h + "</td></tr>\n"
	}
	if lead != "" { // les espaces invisibles repoussent la suite du mail hors de l'aperçu
		lead = `<div style="display: none; mso-hide: all; max-height: 0; max-width: 0; overflow: hidden; opacity: 0; font-size: 1px; line-height: 1px; color: ` + grey + `">` + html.EscapeString(lead) + strings.Repeat(" &#847;&zwnj;&nbsp;", maxLead) + "</div>\n"
	}
	return `<!doctype html>
<html lang="fr"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width"><meta name="color-scheme" content="dark"><title>` + html.EscapeString(c.ServerName) + `</title></head><body bgcolor="` + grey + `" style="margin: 0; padding: 0; background-color: ` + grey + `">
` + lead + `<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" bgcolor="` + grey + `" style="background-color: ` + grey + `"><tr><td align="center" style="padding: 24px 16px">
<table role="presentation" width="680" cellpadding="0" cellspacing="0" border="0" style="width: 100%; max-width: 680px; table-layout: fixed; text-align: left">
` + row(grey, "0 24px 16px", "font-size: 24px; font-weight: bold; color: #f2f2f2", html.EscapeString(c.ServerName)) +
		row(black, "28px 24px 12px", "font-size: 16px; line-height: 1.5; color: #f2f2f2", inner) +
		row(grey, "16px 24px 0", "font-size: 15px; font-style: italic; color: #bababa", html.EscapeString(c.Footer)) +
		"</table></td></tr></table></body></html>\n"
}
