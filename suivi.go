package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Suivi des annonces : le serveur d'envoi est prié de renvoyer un avis de remise (RFC 3461),
// que l'application lit ensuite dans la boîte de l'expéditeur, puis supprime une fois noté dans le journal.
// Elle ne supprime que les avis portant l'identifiant d'une de ses annonces ; les autres mails ne sont jamais modifiés.
// « Reçu » veut dire accepté par le serveur du destinataire, pas forcément arrivé hors des spams.

type Delivery struct {
	ID    string     `json:"id"` // identifiant du mail, repris dans l'avis
	User  string     `json:"user"`
	Name  string     `json:"name"`
	Mail  string     `json:"mail"`
	State string     `json:"state"` // file, attente, recu, retard, refuse, echec, annule, inconnu
	Info  string     `json:"info,omitempty"`
	At    *time.Time `json:"at,omitempty"`
}

type Mailing struct {
	ID      string      `json:"id"`
	Subject string      `json:"subject"`
	Lead    string      `json:"lead,omitempty"` // texte d'aperçu, gardé comme HTML
	HTML    string      `json:"html,omitempty"` // gardé jusqu'au dernier envoi
	By      string      `json:"by"`
	At      time.Time   `json:"at"`
	Gone    bool        `json:"gone,omitempty"` // effacée : il ne reste que de quoi retirer ses avis de la boîte
	To      []*Delivery `json:"to"`
}

const (
	maxMailings = 100
	waitReceipt = 5 * 24 * time.Hour // un serveur abandonne en général avant ce délai
)

type tracker struct {
	mu   sync.Mutex // une seule lecture de la boîte à la fois
	info sync.Mutex
	at   time.Time
	err  string
}

// cleanLead met le texte d'aperçu sur une ligne et refuse ce qui serait coupé.
func cleanLead(t string) (string, error) {
	t = strings.Join(strings.Fields(t), " ")
	if len([]rune(t)) > maxLead {
		return "", bad("Le texte d'aperçu est trop long : " + strconv.Itoa(maxLead) + " caractères au plus.")
	}
	return t, nil
}

// adminPreview montre une annonce telle que cette personne la recevrait. Rien n'est envoyé ni enregistré.
func (a *App) adminPreview(m me, w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ ID, Subject, Lead, HTML string }
	if err := read(r, &q); err != nil {
		return nil, err
	}
	lead, err := cleanLead(q.Lead)
	if err != nil {
		return nil, err
	}
	l, err := a.jf.users(0)
	if err != nil {
		return nil, err
	}
	for _, u := range l {
		if u.ID != q.ID {
			continue
		}
		out := map[string]string{"name": u.Name}
		a.st.view(func(s *State) {
			if x := s.Users[u.ID]; x != nil {
				out["mail"] = x.Mail
			}
			v := map[string]string{"username": u.Name}
			sub, inner := compose(s.Settings, out["mail"], q.Subject, cleanRich(q.HTML), v)
			top := leadOf(lead, inner, s.Settings.vars(v))
			out["subject"], out["lead"], out["html"] = sub, top, mailPage(s.Settings, top, inner)
		})
		return out, nil
	}
	return nil, bad("Ce compte n'existe plus.")
}

// adminMessagePreview montre un mail automatique en cours de saisie, rempli avec des informations d'exemple.
// Rien n'est envoyé ni enregistré, et les liens d'exemple n'ouvrent rien.
func (a *App) adminMessagePreview(m me, w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ Key, Subject, HTML string }
	if err := read(r, &q); err != nil {
		return nil, err
	}
	d := msgOf(q.Key)
	if d == nil || d.subject == "" {
		return nil, bad("Ce message n'est pas un mail.")
	}
	if strings.TrimSpace(q.Subject) == "" { // comme à l'enregistrement : un sujet vide reprend celui d'origine
		q.Subject = d.subject
	}
	c, now := a.settings(), time.Now()
	const name, to = "Camille", "camille@exemple.fr"
	const full = "02/01/2006 15:04"
	v, dest := map[string]string{"username": name, "reason": "Exemple de raison"}, to
	switch q.Key {
	case "ExpiryReminder":
		left := time.Duration(max(1, c.ReminderDays)) * 24 * time.Hour
		v["expiresIn"] = span(left)
		when(v, now.Add(left))
	case "InviteEmail":
		left := 7 * 24 * time.Hour
		v = map[string]string{"inviteURL": c.PublicURL + "/invite/EXEMPLE", "expiresInMinutes": span(left)}
		when(v, now.Add(left))
	case "InviteExpiry":
		v, dest = map[string]string{"code": "Famille", "time": now.Format(full)}, c.FromMail
	case "PasswordReset":
		v = map[string]string{"username": name, "pin": c.PublicURL + "/reinitialiser#EXEMPLE", "expiresInMinutes": plural(30, "minute")}
		when(v, now.Add(30*time.Minute))
	case "UserCreated":
		v, dest = map[string]string{"name": name, "address": to, "code": "Famille", "time": now.Format(full)}, c.FromMail
	case "UserExpiryAdjusted":
		v["newExpiry"] = now.AddDate(1, 0, 0).Format(full)
	case "WelcomeEmail":
		v = a.welcomeVars(name, c.newExpiry(now, [4]int{}), true)
	}
	sub, inner := compose(c, dest, q.Subject, cleanRich(q.HTML), v)
	return map[string]string{"mail": dest, "subject": sub, "html": mailPage(c, "", inner)}, nil
}

// adminAnnounce met une annonce en file : un mail séparé par personne, envoyé par sender.
func (a *App) adminAnnounce(m me, w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		IDs                 []string
		Subject, Lead, HTML string
	}
	if err := read(r, &q); err != nil {
		return nil, err
	}
	q.Subject = strings.Join(strings.Fields(q.Subject), " ")
	if q.Subject == "" || strings.TrimSpace(plainRich(q.HTML)) == "" && !strings.Contains(q.HTML, "<img") {
		return nil, bad("Il manque le sujet ou le message.")
	}
	lead, err := cleanLead(q.Lead)
	if err != nil {
		return nil, err
	}
	l, err := a.jf.users(0)
	if err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, id := range q.IDs {
		want[id] = true
	}
	x := &Mailing{ID: token(), Subject: q.Subject, Lead: lead, HTML: cleanRich(q.HTML), By: "Par l'administrateur " + m.Name, At: time.Now()}
	queued := 0
	err = a.st.edit(func(s *State) error {
		for _, u := range l {
			if !want[u.ID] {
				continue
			}
			d := &Delivery{ID: token(), User: u.ID, Name: u.Name, State: "file"}
			if y := s.Users[u.ID]; y != nil {
				d.Mail = y.Mail
			}
			if why := s.unreachable(u.ID); why != "" {
				d.State, d.Info = "echec", why
			} else {
				queued++
			}
			x.To = append(x.To, d)
		}
		if len(x.To) == 0 {
			return bad("Choisis au moins une personne.")
		}
		keep := []*Mailing{x}
		for _, y := range s.Mailings {
			if len(keep) < maxMailings && time.Since(y.At) < 365*24*time.Hour && !(y.Gone && time.Since(y.At) > waitReceipt) {
				keep = append(keep, y)
			}
		}
		s.Mailings = keep
		return nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"queued": queued, "skipped": len(x.To) - queued, "seconds": max(0, queued-1) * int(a.pause.Seconds())}, nil
}

// unreachable dit pourquoi on ne peut pas écrire à cette personne.
func (s *State) unreachable(id string) string {
	switch u := s.Users[id]; {
	case u == nil || u.Mail == "":
		return "Ce compte n'a pas d'adresse mail."
	case !u.Contact:
		return "Cette personne ne veut pas être contactée."
	}
	return ""
}

func (a *App) sender(ctx context.Context) {
	for {
		wait := time.Second
		if ctx.Err() == nil && a.sendNext() {
			wait = a.pause
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// sendNext envoie le plus ancien mail en file. Il est marqué parti avant l'envoi : après une coupure, personne ne le reçoit deux fois.
func (a *App) sendNext() bool {
	var d Delivery
	var sub, body, lead string
	waiting := false
	a.st.view(func(s *State) {
		for _, m := range s.Mailings {
			for _, x := range m.To {
				waiting = waiting || x.State == "file"
			}
		}
	})
	if !waiting {
		return false
	}
	a.bg.Add(1)
	defer a.bg.Done()
	err := a.st.edit(func(s *State) error {
		for i := len(s.Mailings) - 1; i >= 0; i-- {
			for _, x := range s.Mailings[i].To {
				if x.State != "file" {
					continue
				}
				if why := s.unreachable(x.User); why != "" { // compte supprimé ou choix changé entre-temps
					x.State, x.Info = "echec", why
					continue
				}
				x.State, x.Mail = "attente", s.Users[x.User].Mail
				d, sub, body, lead = *x, s.Mailings[i].Subject, s.Mailings[i].HTML, s.Mailings[i].Lead
				s.Mailings[i].tidy()
				return nil
			}
			s.Mailings[i].tidy()
		}
		return nil
	})
	if err != nil {
		logf("annonce : %v", err)
		return true // réessai après la pause, sans boucle rapide
	}
	if d.ID == "" {
		return false
	}
	asked, err := a.mail.sendTracked(d.Mail, sub, body, lead, map[string]string{"username": d.Name}, d.ID)
	if err == nil && asked {
		return true
	}
	e := a.st.edit(func(s *State) error {
		if x := s.delivery(d.ID); x != nil {
			x.State = "inconnu"
			if err != nil {
				x.State, x.Info = "echec", err.Error()
			}
		}
		return nil
	})
	if e != nil {
		logf("journal des mails : %v", e)
	}
	return true
}

// tidy oublie le texte de l'annonce quand il n'y a plus rien à envoyer.
func (m *Mailing) tidy() {
	for _, d := range m.To {
		if d.State == "file" {
			return
		}
	}
	m.HTML, m.Lead = "", ""
}

// stop annule les mails encore en file, de toutes les annonces si id est vide.
func (s *State) stop(id string) (n int) {
	for _, m := range s.Mailings {
		if id != "" && m.ID != id {
			continue
		}
		for _, d := range m.To {
			if d.State == "file" {
				d.State = "annule"
				n++
			}
		}
		m.tidy()
	}
	return n
}

// adminForget efface une annonce du journal, ou toutes si All est vrai.
func (a *App) adminForget(m me, w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		ID  string
		All bool
	}
	if err := read(r, &q); err != nil {
		return nil, err
	}
	l := []*Mailing{}
	err := a.st.edit(func(s *State) error {
		for _, x := range s.Mailings {
			if x.Gone || !q.All && x.ID != q.ID {
				continue
			}
			for _, d := range x.To {
				if d.State == "file" {
					return bad("Un envoi est en cours : arrête-le ou attends la fin.")
				}
			}
			l = append(l, x)
		}
		for _, x := range l {
			x.Gone, x.Subject, x.By = true, "", ""
			for k, d := range x.To {
				x.To[k] = &Delivery{ID: d.ID, State: d.State}
			}
		}
		return nil
	})
	return map[string]int{"deleted": len(l)}, err
}

func (a *App) adminStop(m me, w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ ID string }
	if err := read(r, &q); err != nil {
		return nil, err
	}
	if q.ID == "" {
		return nil, bad("Annonce inconnue.")
	}
	n := 0
	err := a.st.edit(func(s *State) error { n = s.stop(q.ID); return nil })
	return map[string]int{"stopped": n}, err
}
func (s *State) delivery(id string) *Delivery {
	for _, m := range s.Mailings {
		for _, d := range m.To {
			if d.ID == id {
				return d
			}
		}
	}
	return nil
}

// receipts cherche les nouveaux avis de remise. Sans annonce récente, la boîte n'est pas ouverte.
func (a *App) receipts(force bool) {
	if !a.track.mu.TryLock() {
		return
	}
	defer a.track.mu.Unlock()
	var c Settings
	var last, valid uint32
	var since time.Time
	fresh := false
	a.st.view(func(s *State) {
		c, last, valid = s.Settings, s.MailUID, s.MailValid
		for _, m := range s.Mailings {
			if time.Since(m.At) > waitReceipt {
				continue
			}
			for _, d := range m.To {
				if d.State != "attente" && d.State != "retard" && d.State != "recu" && d.State != "refuse" { // même réglé, un avis peut rester à supprimer
					continue
				}
				if since.IsZero() || m.At.Before(since) {
					since = m.At
				}
				fresh = fresh || d.State == "attente" && time.Since(m.At) < time.Hour
			}
		}
	})
	a.track.info.Lock()
	age := time.Since(a.track.at)
	a.track.info.Unlock()
	if since.IsZero() || !force && age < 15*time.Minute && !fresh {
		return
	}
	uid, v, err := a.mail.readReceipts(c, since.AddDate(0, 0, -1), last, valid, a.record)
	a.track.info.Lock()
	a.track.at, a.track.err = time.Now(), ""
	if err != nil {
		a.track.err = shortErr(err)
		logf("avis de remise : %v", err)
	}
	a.track.info.Unlock()
	if err != nil || uid == last && v == valid {
		return
	}
	if err = a.st.edit(func(s *State) error {
		s.MailUID, s.MailValid = uid, v
		return nil
	}); err != nil {
		logf("avis de remise : %v", err)
	}
}

// record inscrit les avis dans le journal et rend les numéros de ceux qui concernent une annonce.
func (a *App) record(l []receipt) (mine []uint32, err error) {
	err = a.st.edit(func(s *State) error {
		for _, r := range l {
			for _, id := range r.ids {
				if d := s.delivery(id); d != nil {
					if d.apply(r); d.User == "" { // annonce effacée : rien à garder
						d.Info = ""
					}
					mine = append(mine, r.uid)
					break
				}
			}
		}
		return nil
	})
	return mine, err
}

// watch relève souvent la boîte juste après une annonce, pour que les avis n'y restent pas.
func (a *App) watch(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(15 * time.Second):
		}
		busy := false
		a.st.view(func(s *State) {
			for _, m := range s.Mailings {
				for _, d := range m.To {
					busy = busy || d.State == "attente" && time.Since(m.At) < 15*time.Minute
				}
			}
		})
		if busy {
			a.receipts(false)
		}
	}
}

type receipt struct {
	uid   uint32
	ids   []string
	state string
	info  string
	at    time.Time
}

// apply : un refus l'emporte toujours, un simple retard n'efface jamais une remise.
func (d *Delivery) apply(r receipt) {
	if d.State == "refuse" || d.State == "recu" && r.state == "retard" {
		return
	}
	t := r.at
	d.State, d.Info, d.At = r.state, r.info, &t
}

var (
	idRe     = regexp.MustCompile(`\b[0-9a-f]{32}\b`)
	statusRe = regexp.MustCompile(`(?i)content-type:\s*message/(?:global-)?delivery-status`)
	actionRe = regexp.MustCompile(`(?im)^Action:\s*([a-z]+)`)
	codeRe   = regexp.MustCompile(`(?im)^Status:\s*(\d\.\d{1,3}\.\d{1,3})`)
	diagRe   = regexp.MustCompile(`(?im)^Diagnostic-Code:\s*([^\r\n]*(?:\r?\n[ \t]+[^\r\n]*)*)`)
)

func parseReceipt(raw []byte) (r receipt, ok bool) {
	p := statusRe.FindIndex(raw)
	if p == nil {
		return r, false
	}
	part := raw[p[1]:]
	m := actionRe.FindSubmatch(part)
	if m == nil {
		return r, false
	}
	code := ""
	if x := codeRe.FindSubmatch(part); x != nil {
		code = string(x[1])
	}
	switch strings.ToLower(string(m[1])) {
	case "delivered", "relayed", "expanded":
		r.state = "recu"
	case "delayed":
		r.state = "retard"
	case "failed":
		r.state, r.info = "refuse", reason(code)
		if x := diagRe.FindSubmatch(part); x != nil {
			_, t, cut := strings.Cut(string(x[1]), ";")
			if !cut {
				t = string(x[1])
			}
			r.info = strings.TrimSpace(r.info + " " + shortErr(errors.New(strings.ToValidUTF8(t, "?"))))
		}
	default:
		return r, false
	}
	for _, x := range idRe.FindAll(part, -1) {
		r.ids = append(r.ids, string(x))
	}
	r.at = time.Now()
	if x, err := mail.ReadMessage(bytes.NewReader(raw)); err == nil {
		if t, err := x.Header.Date(); err == nil && t.Before(r.at) {
			r.at = t
		}
	}
	return r, len(r.ids) > 0
}

func reason(code string) string {
	switch {
	case code == "5.1.1" || code == "5.1.10" || code == "5.1.6":
		return "Adresse inexistante."
	case code == "5.1.2" || code == "5.4.4":
		return "Domaine introuvable."
	case code == "5.2.2" || code == "4.2.2":
		return "Boîte pleine."
	case code == "5.2.1":
		return "Boîte désactivée."
	case strings.HasPrefix(code, "5.7."):
		return "Refusé par la protection du destinataire."
	}
	return "Refusé par le serveur du destinataire."
}

// --- lecture de la boîte (IMAP), le strict nécessaire

type imap struct {
	c net.Conn
	r *bufio.Reader
	n int
}

const maxNotice = 100_000

func (i *imap) line() (string, []byte, error) {
	var lit []byte
	full := ""
	for {
		s, err := i.r.ReadSlice('\n')
		if err != nil {
			return "", nil, err
		}
		l := strings.TrimRight(string(s), "\r\n")
		full += l
		p := strings.LastIndexByte(l, '{')
		if p < 0 || !strings.HasSuffix(l, "}") {
			return full, lit, nil
		}
		n, err := strconv.Atoi(l[p+1 : len(l)-1])
		if err != nil {
			return full, lit, nil
		}
		if n < 0 || n > 2*maxNotice {
			return "", nil, errors.New("réponse trop longue")
		}
		b := make([]byte, n)
		if _, err = io.ReadFull(i.r, b); err != nil {
			return "", nil, err
		}
		lit = append(lit, b...)
	}
}

// cmd envoie une commande. secret est la réponse à donner si le serveur la demande.
func (i *imap) cmd(q, secret string) (lines []string, lit []byte, err error) {
	i.n++
	tag := fmt.Sprintf("a%d ", i.n)
	if _, err = io.WriteString(i.c, tag+q+"\r\n"); err != nil {
		return nil, nil, err
	}
	for {
		l, b, err := i.line()
		if err != nil {
			return nil, nil, err
		}
		if strings.HasPrefix(l, "+") {
			if _, err = io.WriteString(i.c, secret+"\r\n"); err != nil {
				return nil, nil, err
			}
			secret = ""
			continue
		}
		if t, ok := strings.CutPrefix(l, tag); ok {
			if !strings.HasPrefix(strings.ToUpper(t), "OK") {
				return nil, nil, errors.New("la boîte de réception répond : " + t)
			}
			return lines, lit, nil
		}
		lines, lit = append(lines, l), append(lit, b...)
	}
}

var validRe = regexp.MustCompile(`(?i)\[UIDVALIDITY (\d+)\]`)

// readReceipts lit les avis arrivés après le message n° last, les confie à note, puis supprime ceux que note a reconnus.
// La lecture se fait avec EXAMINE : aucun mail n'est modifié, pas même « non lu ».
func (m *Mailer) readReceipts(c Settings, since time.Time, last, valid uint32, note func([]receipt) ([]uint32, error)) (uint32, uint32, error) {
	fail := func(err error) (uint32, uint32, error) { return 0, 0, err }
	host := or(c.IMAPHost, c.SMTPHost)
	d := &net.Dialer{Timeout: 15 * time.Second}
	var conn net.Conn
	var err error
	if m.plainIMAP != "" {
		conn, err = d.Dial("tcp", m.plainIMAP)
	} else {
		conn, err = tls.DialWithDialer(d, "tcp", net.JoinHostPort(host, "993"), &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
	}
	if err != nil {
		return fail(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(60 * time.Second))
	i := &imap{c: conn, r: bufio.NewReaderSize(conn, 64<<10)}
	if l, _, err := i.line(); err != nil {
		return fail(err)
	} else if !strings.HasPrefix(l, "* OK") {
		return fail(errors.New("la boîte de réception refuse la connexion"))
	}
	if _, _, err = i.cmd("AUTHENTICATE PLAIN", base64.StdEncoding.EncodeToString([]byte("\x00"+c.SMTPUser+"\x00"+m.st.secret("smtp")))); err != nil {
		return fail(err)
	}
	l, _, err := i.cmd("EXAMINE INBOX", "")
	if err != nil {
		return fail(err)
	}
	if x := validRe.FindStringSubmatch(strings.Join(l, "\n")); x != nil {
		n, _ := strconv.ParseUint(x[1], 10, 32)
		if uint32(n) != valid { // boîte recréée : les numéros repartent de zéro
			valid, last = uint32(n), 0
		}
	}
	l, _, err = i.cmd(fmt.Sprintf(`UID SEARCH UID %d:* SINCE %s OR FROM "mailer-daemon" HEADER Content-Type "multipart/report"`, uint64(last)+1, since.Format("2-Jan-2006")), "")
	if err != nil {
		return fail(err)
	}
	out, top, done := []receipt{}, last, 0
	for _, x := range l {
		t, ok := strings.CutPrefix(x, "* SEARCH")
		if !ok {
			continue
		}
		for _, f := range strings.Fields(t) {
			n, err := strconv.ParseUint(f, 10, 32)
			if err != nil || uint32(n) <= last || done >= 300 { // la suite viendra à la prochaine lecture
				continue
			}
			_, raw, err := i.cmd(fmt.Sprintf("UID FETCH %d BODY.PEEK[]<0.%d>", n, maxNotice), "")
			if err != nil {
				return fail(err)
			}
			done++
			top = max(top, uint32(n))
			if r, ok := parseReceipt(raw); ok {
				r.uid = uint32(n)
				out = append(out, r)
			}
		}
	}
	if len(out) > 0 {
		mine, err := note(out)
		if err == nil && len(mine) > 0 {
			err = i.remove(mine)
		}
		if err != nil { // last n'avance pas : nouvel essai à la prochaine lecture
			return fail(err)
		}
	}
	i.cmd("LOGOUT", "")
	return top, valid, nil
}

// remove supprime ces messages et eux seuls. Un EXPUNGE sans numéro effacerait aussi ceux que l'utilisateur a marqués.
func (i *imap) remove(uids []uint32) error {
	l, _, err := i.cmd("CAPABILITY", "")
	if err != nil {
		return err
	}
	if !strings.Contains(strings.ToUpper(strings.Join(l, " ")+" "), " UIDPLUS ") {
		return errors.New("ce serveur ne permet pas de supprimer les avis de remise")
	}
	if _, _, err = i.cmd("SELECT INBOX", ""); err != nil {
		return err
	}
	for _, n := range uids {
		if _, _, err = i.cmd(fmt.Sprintf(`UID STORE %d +FLAGS.SILENT (\Deleted)`, n), ""); err != nil {
			return err
		}
		if _, _, err = i.cmd(fmt.Sprintf("UID EXPUNGE %d", n), ""); err != nil {
			return err
		}
	}
	return nil
}

// --- page

func (a *App) mailings(m me, w http.ResponseWriter, r *http.Request) (any, error) {
	if r.Method == "POST" {
		a.receipts(true)
	}
	out := []Mailing{}
	a.st.view(func(s *State) {
		for _, x := range s.Mailings {
			if x.Gone {
				continue
			}
			y := *x
			y.To, y.HTML = nil, ""
			for _, d := range x.To {
				z := *d
				z.ID = ""
				if (z.State == "attente" || z.State == "retard") && time.Since(x.At) > waitReceipt {
					z.State = "inconnu"
				}
				y.To = append(y.To, &z)
			}
			out = append(out, y)
		}
	})
	a.track.info.Lock()
	defer a.track.info.Unlock()
	return map[string]any{"mailings": out, "error": a.track.err}, nil
}
