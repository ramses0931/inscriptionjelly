package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

type sectionFn func(m me, w http.ResponseWriter, r *http.Request) (any, error)

func (a *App) adminRoutes(m *http.ServeMux) {
	on := func(path string, fn sectionFn) { m.HandleFunc(path, a.withAdmin(fn)) }
	sure := func(path string, fn sectionFn) { // action sensible : mot de passe redemandé depuis moins de 5 minutes
		on(path, func(m me, w http.ResponseWriter, r *http.Request) (any, error) {
			if !a.auth.elevated(m.key) {
				return nil, httpErr{428, "Confirme ton mot de passe pour cette action."}
			}
			return fn(m, w, r)
		})
	}

	on("GET /api/admin/state", a.adminState)
	on("GET "+quietPath+"/news", a.adminNews)
	on("POST "+quietPath, a.adminCheckUpdate)
	on("GET "+quietPath, func(m me, w http.ResponseWriter, r *http.Request) (any, error) {
		up, _ := a.update.Load().(string)
		return map[string]string{"update": up}, nil
	})
	on("POST /api/admin/confirm", func(m me, w http.ResponseWriter, r *http.Request) (any, error) {
		var q struct{ Password string }
		if err := read(r, &q); err != nil {
			return nil, err
		}
		if _, err := a.login(r, m.Name, q.Password); err != nil {
			return nil, err
		}
		a.auth.elevate(m.key)
		return nil, nil
	})
	on("GET /api/admin/mailings", a.mailings)
	on("POST /api/admin/mailings", a.mailings)
	on("POST /api/admin/mailings/stop", a.adminStop)
	on("POST /api/admin/announce", a.adminAnnounce)
	on("POST /api/admin/announce/preview", a.adminPreview)
	on("POST /api/admin/users", a.adminAdd)
	on("POST /api/admin/user", a.adminUser)
	sure("POST /api/admin/user/sensitive", a.adminSensitive)

	on("POST /api/admin/invites", a.adminInvite)
	on("POST /api/admin/invites/send", a.adminInviteSend)
	on("POST /api/admin/invites/edit", func(m me, w http.ResponseWriter, r *http.Request) (any, error) {
		var q struct {
			ID                         string
			From                       *string // autre compte à copier ; vide : le compte modèle ; absent : inchangé
			NotifyExpiry, NotifyCreate bool
			Delete                     bool
		}
		if err := read(r, &q); err != nil {
			return nil, err
		}
		var own *Profile
		if q.From != nil {
			var err error
			if own, err = a.copyOf(*q.From); err != nil {
				return nil, err
			}
		}
		return nil, a.st.edit(func(s *State) error {
			for k, i := range s.Invites {
				if i.ID != q.ID {
					continue
				}
				if q.Delete {
					s.Invites = append(s.Invites[:k:k], s.Invites[k+1:]...)
					s.log("Invitation supprimée ou expirée", "Invitation supprimée : "+i.Label, "Par l'administrateur "+m.Name)
					return nil
				}
				if q.From != nil {
					i.Copy = own
				}
				i.NotifyExpiry, i.NotifyCreate = q.NotifyExpiry, q.NotifyCreate
				return nil
			}
			return bad("Cette invitation n'existe plus.")
		})
	})

	on("POST /api/admin/templates", func(m me, w http.ResponseWriter, r *http.Request) (any, error) {
		var q struct {
			Name, Subject, Lead, HTML string
			Delete                    bool
		}
		if err := read(r, &q); err != nil {
			return nil, err
		}
		q.Name = strings.TrimSpace(q.Name)
		if q.Name == "" || len(q.Name) > 80 {
			return nil, bad("Donne un nom au modèle.")
		}
		lead, err := cleanLead(q.Lead)
		if err != nil {
			return nil, err
		}
		return nil, a.st.edit(func(s *State) error {
			l := []*Template{}
			for _, t := range s.Templates {
				if t.Name != q.Name {
					l = append(l, t)
				}
			}
			if !q.Delete {
				l = append(l, &Template{q.Name, strings.TrimSpace(q.Subject), lead, cleanRich(q.HTML)})
			}
			s.Templates = l
			return nil
		})
	})

	on("POST /api/admin/messages/preview", a.adminMessagePreview)
	on("POST /api/admin/messages", func(m me, w http.ResponseWriter, r *http.Request) (any, error) {
		var q struct{ Key, Subject, HTML string }
		if err := read(r, &q); err != nil {
			return nil, err
		}
		d := msgOf(q.Key)
		if d == nil {
			return nil, bad("Message inconnu.")
		}
		q.Subject = strings.Join(strings.Fields(q.Subject), " ")
		h := cleanRich(q.HTML)
		return nil, a.st.edit(func(s *State) error {
			if h == "" {
				delete(s.Messages, q.Key)
			} else {
				s.Messages[q.Key] = h
			}
			if s.Settings.Subjects == nil {
				s.Settings.Subjects = map[string]string{}
			}
			if q.Subject == "" || q.Subject == d.subject {
				delete(s.Settings.Subjects, q.Key)
			} else {
				s.Settings.Subjects[q.Key] = q.Subject
			}
			return nil
		})
	})

	on("POST /api/admin/reference", a.adminReference)
	sure("POST /api/admin/settings", a.adminSettings)
	sure("POST /api/admin/mail-setup", a.adminMailSetup)
	on("POST /api/admin/mail-provider", func(m me, w http.ResponseWriter, r *http.Request) (any, error) {
		var q struct{ Mail string }
		if err := read(r, &q); err != nil {
			return nil, err
		}
		return a.mail.askProvider(q.Mail), nil
	})
	on("POST /api/admin/test-mail", func(m me, w http.ResponseWriter, r *http.Request) (any, error) {
		var q struct{ To string }
		if err := read(r, &q); err != nil {
			return nil, err
		}
		if err := a.mail.send(q.To, "Mail d'essai", essai, nil); err != nil {
			return nil, bad(err.Error())
		}
		return nil, nil
	})
	on("POST /api/admin/activity/delete", func(m me, w http.ResponseWriter, r *http.Request) (any, error) {
		var q struct{ ID, Kind string } // une ligne, ou toutes celles d'une catégorie
		if err := read(r, &q); err != nil {
			return nil, err
		}
		if q.ID == "" && q.Kind == "" {
			return nil, bad("Rien à effacer.")
		}
		n, safe := 0, false
		err := a.st.edit(func(s *State) error {
			keep := s.Activity[:0:0]
			for _, x := range s.Activity {
				if q.ID != "" && x.ID != q.ID || q.ID == "" && x.Kind != q.Kind {
					keep = append(keep, x)
					continue
				}
				n, safe = n+1, safe || x.Kind == "Sécurité"
			}
			if safe && !a.auth.elevated(m.key) {
				return httpErr{428, "Confirme ton mot de passe pour cette action."}
			}
			s.Activity = keep
			return nil
		})
		if err == nil && safe { // seule trace restante : le journal du conteneur
			logf("journal de sécurité : %d ligne(s) effacée(s) par %s", n, m.Name)
		}
		return map[string]int{"deleted": n}, err
	})
	on("POST /api/admin/mailings/delete", a.adminForget)
	on("POST /api/admin/backups", func(m me, w http.ResponseWriter, r *http.Request) (any, error) {
		n, err := a.st.backup("-manuelle")
		return map[string]string{"name": n}, err
	})
	sure("POST /api/admin/backups/restore", func(m me, w http.ResponseWriter, r *http.Request) (any, error) {
		var q struct{ Name string }
		if err := read(r, &q); err != nil {
			return nil, err
		}
		if err := a.st.restore(q.Name); err != nil {
			return nil, bad(shortErr(err))
		}
		a.jf.forget()
		a.log("Sécurité", "Sauvegarde restaurée : "+q.Name, "Par l'administrateur "+m.Name)
		return nil, nil
	})
}

func (a *Auth) elevate(k string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s := a.sessions[k]; s != nil {
		s.sure = time.Now()
	}
}

func (a *Auth) elevated(k string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.sessions[k]
	return s != nil && time.Since(s.sure) < 5*time.Minute
}

func (a *App) adminState(m me, w http.ResponseWriter, r *http.Request) (any, error) {
	age := 20 * time.Second
	if r.URL.Query().Get("frais") != "" {
		age = 0
		a.jf.mu.Lock()
		a.jf.foldAt = time.Time{}
		a.jf.mu.Unlock()
	}
	l, err := a.jf.users(age)
	if err != nil {
		return nil, err
	}
	tech := a.jf.technical()
	type row struct {
		ID, Name, Mail, Label                      string
		Contact, Admin, JfAdmin, Off, Fixed, Never bool
		Expiry, Last                               *time.Time
		Rights                                     rights
	}
	folders, err := a.jf.folders()
	if err != nil {
		logf("bibliothèques : %v", err)
	}
	can := map[string]rights{}
	for _, u := range l {
		can[u.ID] = rightsOf(u.Policy, folders)
	}
	type msg struct {
		Key, Subject, HTML string
		Custom, Mail       bool
	}
	out := map[string]any{"me": map[string]any{"id": m.ID, "name": m.Name}, "version": version, "backups": a.st.backups()}
	up, _ := a.update.Load().(string)
	out["update"] = up
	var ref *Profile
	a.st.view(func(s *State) {
		rows := []row{}
		for _, u := range l {
			x := User{Contact: true}
			if y := s.Users[u.ID]; y != nil {
				x = *y
			}
			x.Expiry = x.end(u)
			never := s.never(u)
			if never {
				x.Expiry = nil
			}
			rows = append(rows, row{u.ID, u.Name, x.Mail, x.Label, x.Contact, x.Admin, u.is("IsAdministrator"), u.is("IsDisabled"), u.ID == tech, never, x.Expiry, u.seen(), can[u.ID]})
		}
		if p := s.ref(); p != nil {
			ref = p
		}
		ms := []msg{}
		for _, d := range msgDefs {
			sub, body := s.message(d.key)
			ms = append(ms, msg{d.key, sub, body, s.Messages[d.key] != "", d.subject != ""})
		}
		inv := []*Invite{}
		for _, i := range s.Invites {
			c := *i
			if c.Copy != nil { // le nom du compte suffit à la page
				c.Copy = &Profile{ID: c.Copy.ID, From: c.Copy.From, Name: c.Copy.Name}
				if u := i.Copy.account(l); u != nil {
					c.Copy.ID = u.ID
				}
			}
			inv = append(inv, &c)
		}
		sort.Slice(inv, func(i, j int) bool { return inv[i].Created.After(inv[j].Created) })
		// copie sous verrou : la réponse est écrite après
		b, _ := json.Marshal(map[string]any{"invites": inv, "templates": s.Templates, "activity": s.Activity, "settings": s.Settings})
		var c map[string]json.RawMessage
		json.Unmarshal(b, &c)
		for k, v := range c {
			out[k] = v
		}
		out["users"], out["folders"], out["messages"], out["logo"] = rows, folders, ms, logoTag(s.logo())
	})
	if ref != nil {
		x := map[string]any{"id": ref.ID, "name": or(ref.From, ref.Name), "missing": true}
		if u := ref.account(l); u != nil {
			x["id"], x["name"], x["missing"], x["rights"] = u.ID, u.Name, false, can[u.ID]
		} else {
			x["rights"] = rightsOf(ref.Policy, folders)
		}
		out["reference"] = x
	}
	return out, nil
}

func (a *App) adminAdd(m me, w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		Name, Mail, Password string
		From                 string // compte à copier ; vide : le compte modèle
		Welcome              bool
	}
	if err := read(r, &q); err != nil {
		return nil, err
	}
	q.Name, q.Mail = strings.TrimSpace(q.Name), strings.TrimSpace(q.Mail)
	if !nameRe.MatchString(q.Name) {
		return nil, bad("Ce nom d'utilisateur n'est pas valide.")
	}
	if (q.Mail != "" || q.Welcome) && !validMail(q.Mail) {
		return nil, bad("Écris une adresse mail valide, ou désactive le mail de bienvenue.")
	}
	if err := a.settings().checkPassword(q.Password); err != nil {
		return nil, bad(err.Error())
	}
	a.signup.Lock()
	defer a.signup.Unlock()
	own, err := a.copyOf(q.From)
	if err != nil {
		return nil, err
	}
	u, err := a.newAccount(q.Name, q.Password, own)
	if err != nil {
		return nil, err
	}
	var sub, body string
	var exp *time.Time
	err = a.st.edit(func(s *State) error {
		now := time.Now()
		x := User{Name: u.Name, Mail: q.Mail, Contact: true, Since: &now}
		if !s.never(u) {
			exp = s.Settings.newExpiry(time.Now(), [4]int{})
			x.Expiry, x.Span = exp, s.Settings.newSpan()
		}
		*s.user(u.ID) = x
		s.log("Création de compte", "Compte créé : "+u.Name, "Par l'administrateur "+m.Name)
		sub, body = s.message("WelcomeEmail")
		return nil
	})
	if err != nil {
		if e := a.jf.delete(u.ID); e != nil {
			logf("compte %s non retiré : %v", u.Name, e)
		}
		return nil, err
	}
	out := map[string]string{"note": ""}
	if q.Welcome {
		out["note"] = "Mail de bienvenue envoyé."
		if e := a.mail.send(q.Mail, sub, body, a.welcomeVars(u.Name, exp, true)); e != nil {
			out["note"] = "Mail de bienvenue non envoyé. " + e.Error()
		}
	}
	return out, nil
}

type userReq struct {
	ID, Do, Value, Subject, HTML, Reason string
	On, Notify, Rights, Home             bool
	Auto                                 bool // retour à l'expiration automatique
	Contact                              bool
	From                                 string // compte à copier ; vide : le compte modèle
	Until                                *time.Time
	Add                                  [4]int
	FromPrevious                         bool
	Libraries                            string // droits : "all", "some" avec Folders ; vide : inchangé
	Folders                              []string
	Download                             *bool // vide : inchangé
}

// note envoie un message lié à une action et renvoie une phrase pour l'administrateur.
func (a *App) note(u JUser, key, reason string, extra map[string]string) string {
	var mail, sub, body string
	ok := true
	a.st.view(func(s *State) {
		if x := s.Users[u.ID]; x != nil {
			mail, ok = x.Mail, x.Contact
		}
		sub, body = s.message(key)
	})
	if mail == "" {
		return "Pas de mail : ce compte n'a pas d'adresse."
	}
	if !ok {
		return "Pas de mail : cette personne ne veut pas être contactée."
	}
	v := map[string]string{"username": u.Name, "reason": reason}
	for k, x := range extra {
		v[k] = x
	}
	if err := a.mail.send(mail, sub, body, v); err != nil {
		return "Mail non envoyé. " + err.Error()
	}
	return "Mail envoyé."
}

func (a *App) adminUser(m me, w http.ResponseWriter, r *http.Request) (any, error) {
	var q userReq
	if err := read(r, &q); err != nil {
		return nil, err
	}
	u, err := a.jf.user(q.ID, 0)
	if err != nil {
		return nil, err
	}
	by, note := "Par l'administrateur "+m.Name, ""
	edit := func(fn func(s *State, x *User) error) error {
		return a.st.edit(func(s *State) error { x := s.user(u.ID); x.Name = u.Name; return fn(s, x) })
	}
	switch q.Do {
	case "label":
		if len(q.Value) > 60 {
			return nil, bad("L'étiquette est trop longue.")
		}
		err = edit(func(s *State, x *User) error { x.Label = strings.TrimSpace(q.Value); return nil })
	case "mail":
		v := strings.TrimSpace(q.Value)
		if v != "" && !validMail(v) {
			return nil, bad("Écris une adresse mail valide.")
		}
		err = edit(func(s *State, x *User) error {
			if x.Mail != v {
				s.dropResets(u.ID)
				s.log("", "Adresse mail changée : "+u.Name, by)
			}
			x.Mail = v
			return nil
		})
	case "contact":
		err = edit(func(s *State, x *User) error { x.Contact = q.Contact; return nil })
	case "disable", "enable":
		off := q.Do == "disable"
		if off && (u.ID == m.ID || u.ID == a.jf.technical()) {
			return nil, bad("Le compte " + u.Name + " sert à administrer : il ne peut pas être désactivé ici.")
		}
		if err = a.jf.setDisabled(u.ID, off); err != nil {
			return nil, err
		}
		if off {
			a.auth.closeUser(u.ID, "")
		}
		err = edit(func(s *State, x *User) error {
			x.Cut = false
			if off {
				s.log("Compte désactivé", "Compte désactivé : "+u.Name, by)
				return nil
			}
			if x.Expiry != nil && !x.Expiry.After(time.Now()) { // sinon il serait aussitôt désactivé à nouveau
				x.Expiry, note = nil, "Son expiration était dépassée : elle a été retirée. "
				if x.Span != [4]int{} {
					t := addSpan(time.Now(), x.Span)
					x.Expiry, x.Reminded, note = &t, false, "Son délai d'expiration repart d'aujourd'hui. "
				}
			}
			if x.Expiry == nil && !s.never(u) {
				if t := s.Settings.newExpiry(time.Now(), [4]int{}); t != nil {
					x.Expiry, x.Span, x.Reminded, note = t, s.Settings.newSpan(), false, "Son délai d'expiration repart d'aujourd'hui. "
				}
			}
			now := time.Now()
			x.Expired, x.Since = false, &now
			s.log("Compte activé", "Compte réactivé : "+u.Name, by)
			return nil
		})
		if err == nil && q.Notify {
			note += a.note(u, map[bool]string{true: "UserDisabled", false: "UserEnabled"}[off], q.Reason, nil)
		}
	case "expiry":
		var end *time.Time
		err = edit(func(s *State, x *User) error {
			t := time.Now() // une date choisie à la main est fixe : Span à 0, ni l'activité ni les réglages ne la changent
			switch {
			case q.Auto:
				if s.never(u) {
					return bad("Le compte " + u.Name + " est un administrateur ou le compte modèle : il n'expire jamais.")
				}
				x.Expiry, x.Span, x.Reminded, x.Expired = nil, [4]int{}, false, false
				if x.Since == nil && u.seen() == nil {
					x.Since = &t
				}
				if e, ok := s.automatic(u, t); ok { // désactivé : sa date viendra à la réactivation
					x.Expiry, x.Span, end = e, s.Settings.newSpan(), e
				}
				return nil
			case q.Until != nil:
				t = *q.Until
			case q.Add != [4]int{}:
				for _, n := range q.Add {
					if n < 0 || n > 10000 {
						return bad("La durée n'est pas valide.")
					}
				}
				if e := x.end(u); q.FromPrevious && e != nil && e.After(t) {
					t = *e
				}
				t = addSpan(t, q.Add)
			default:
				// suppression : le délai repart d'aujourd'hui, comme pour un compte neuf
				x.Expiry, x.Span, x.Since, x.Reminded, x.Expired = nil, [4]int{}, &t, false, false
				if e := s.Settings.newExpiry(t, [4]int{}); e != nil && !s.never(u) {
					x.Expiry, x.Span, end = e, s.Settings.newSpan(), e
				}
				return nil
			}
			if s.never(u) {
				return bad("Le compte " + u.Name + " est un administrateur ou le compte modèle : il n'expire jamais.")
			}
			if !t.After(time.Now()) {
				return bad("La date d'expiration doit être dans le futur.")
			}
			x.Expiry, x.Span, x.Reminded, x.Expired, end = &t, [4]int{}, false, false, &t
			return nil
		})
		if err == nil && q.Notify {
			n := "jamais"
			if end != nil {
				n = end.Local().Format("02/01/2006 15:04")
			}
			note = a.note(u, "UserExpiryAdjusted", q.Reason, map[string]string{"newExpiry": n})
		}
	case "reset":
		if err = a.sendReset(u, 30*time.Minute); err != nil {
			return nil, bad(err.Error())
		}
		note = "Lien envoyé, valable 30 minutes."
	case "rights":
		if u.is("IsAdministrator") {
			return nil, bad("Le compte " + u.Name + " est administrateur de Jellyfin : il a tous les droits.")
		}
		if q.Libraries == "" && q.Download == nil && !q.Home {
			return nil, bad("Choisis au moins une chose à changer.")
		}
		var p *Profile
		if q.Home { // interface du modèle, lue avant de changer quoi que ce soit
			if p, err = a.model(true); err != nil {
				return nil, err
			}
		}
		if err = a.jf.setRights(u.ID, q.Libraries, q.Folders, q.Download); err != nil {
			return nil, err
		}
		if p != nil {
			if err = a.jf.apply(u.ID, p, false, true); err != nil {
				return nil, err
			}
		}
		note = "Droits enregistrés."
		if q.Libraries == "" && q.Download == nil {
			note = "Interface du modèle remise."
		} else if p != nil {
			note = "Droits enregistrés, interface du modèle remise."
		}
		err = edit(func(s *State, x *User) error { s.log("", "Droits modifiés : "+u.Name, by); return nil })
	case "modify":
		if u.ID == a.jf.technical() {
			return nil, bad("Les droits du compte technique ne peuvent pas être modifiés ici.")
		}
		var p *Profile
		if p, err = a.copyOf(q.From); err != nil {
			return nil, err
		}
		if p == nil {
			if p, err = a.model(q.Home); err != nil {
				return nil, err
			}
		}
		err = a.jf.apply(u.ID, p, q.Rights, q.Home)
		note = "Paramètres appliqués."
	default:
		return nil, bad("Action inconnue.")
	}
	return map[string]string{"note": note}, err
}

func (a *App) adminSensitive(m me, w http.ResponseWriter, r *http.Request) (any, error) {
	var q userReq
	if err := read(r, &q); err != nil {
		return nil, err
	}
	u, err := a.jf.user(q.ID, 0)
	if err != nil {
		return nil, err
	}
	by, note := "Par l'administrateur "+m.Name, ""
	switch q.Do {
	case "delete":
		if u.ID == m.ID || u.ID == a.jf.technical() {
			return nil, bad("Le compte " + u.Name + " sert à administrer : il ne peut pas être supprimé ici.")
		}
		if err = a.jf.delete(u.ID); err != nil {
			return nil, err
		}
		if q.Notify {
			note = a.note(u, "UserDeleted", q.Reason, nil)
		}
		a.auth.closeUser(u.ID, "")
		err = a.st.edit(func(s *State) error {
			delete(s.Users, u.ID)
			s.dropResets(u.ID)
			s.log("Suppression de compte", "Compte supprimé : "+u.Name, by)
			return nil
		})
	case "admin":
		if !q.On && u.ID == m.ID {
			return nil, bad("Tu ne peux pas retirer ton propre accès.")
		}
		if !q.On && u.is("IsAdministrator") {
			return nil, bad(u.Name + " est administrateur de Jellyfin : son accès vient de là.")
		}
		err = a.st.edit(func(s *State) error {
			x := s.user(u.ID)
			x.Name, x.Admin = u.Name, q.On
			t := "Accès admin retiré : "
			if q.On {
				t = "Accès admin donné : "
			}
			s.log("Sécurité", t+u.Name, by)
			return nil
		})
	default:
		return nil, bad("Action inconnue.")
	}
	return map[string]string{"note": note}, err
}

func (a *App) adminInvite(m me, w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		Label, UserLabel string
		From             string // compte à copier ; vide : le compte modèle
		Life, Account    [4]int
		Max              int
	}
	if err := read(r, &q); err != nil {
		return nil, err
	}
	for _, n := range append(q.Life[:], q.Account[:]...) {
		if n < 0 || n > 10000 {
			return nil, bad("Une durée n'est pas valide.")
		}
	}
	if q.Life == [4]int{} {
		return nil, bad("Donne une durée à l'invitation.")
	}
	if q.Max < 0 || q.Max > 1000 || len(q.Label) > 80 || len(q.UserLabel) > 60 {
		return nil, bad("Le nombre d'utilisations ou un nom n'est pas valide.")
	}
	own, err := a.copyOf(q.From)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	i := &Invite{ID: token(), Label: or(strings.TrimSpace(q.Label), "Sans nom"), Created: now, Until: addSpan(now, q.Life), Max: q.Max, Copy: own, UserLabel: strings.TrimSpace(q.UserLabel), Account: q.Account, UsedBy: []Use{}, Links: []Link{{Code: token()}}}
	err = a.st.edit(func(s *State) error {
		if own == nil && s.ref() == nil {
			return bad("Choisis d'abord les droits et l'interface des nouveaux comptes, dans les réglages.")
		}
		s.Invites = append(s.Invites, i)
		s.log("Invitation créée", "Invitation créée : "+i.Label, "Par l'administrateur "+m.Name)
		return nil
	})
	return map[string]string{"id": i.ID}, err
}

func (a *App) adminInviteSend(m me, w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ ID, To string }
	if err := read(r, &q); err != nil {
		return nil, err
	}
	q.To = strings.TrimSpace(q.To)
	if !validMail(q.To) {
		return nil, bad("Écris une adresse mail valide.")
	}
	l := Link{token(), q.To}
	var sub, body, base string
	var old []Link // remis en place si le mail ne part pas
	var until time.Time
	find := func(s *State) *Invite {
		for _, i := range s.Invites {
			if i.ID == q.ID && i.open() {
				return i
			}
		}
		return nil
	}
	err := a.st.edit(func(s *State) error {
		i := find(s)
		if i == nil {
			return bad("Cette invitation n'existe plus.")
		}
		// Un nouvel envoi à la même personne remplace son ancien lien.
		k := []Link{}
		for _, x := range i.Links {
			if !strings.EqualFold(x.Mail, q.To) {
				k = append(k, x)
			} else {
				old = append(old, x)
			}
		}
		i.Links = append(k, l)
		until, base = i.Until, s.Settings.PublicURL
		sub, body = s.message("InviteEmail")
		return nil
	})
	if err != nil {
		return nil, err
	}
	v := map[string]string{"inviteURL": base + "/invite/" + l.Code, "expiresInMinutes": span(time.Until(until))}
	when(v, until)
	if err = a.mail.send(q.To, sub, body, v); err != nil {
		e := a.st.edit(func(s *State) error {
			if i := find(s); i != nil {
				for k, x := range i.Links {
					if x.Code == l.Code {
						i.Links = append(append(i.Links[:k:k], old...), i.Links[k+1:]...)
						break
					}
				}
			}
			return nil
		})
		return nil, bad(errors.Join(err, e).Error())
	}
	return nil, nil
}

func span(d time.Duration) string {
	m := max(0, int(d.Round(time.Minute).Minutes()))
	switch {
	case m >= 1440:
		t := plural(m/1440, "jour")
		if h := m % 1440 / 60; h > 0 {
			t += " et " + plural(h, "heure")
		}
		return t
	case m >= 60:
		t := plural(m/60, "heure")
		if m%60 > 0 {
			t += " et " + plural(m%60, "minute")
		}
		return t
	}
	return plural(m, "minute")
}

// copyOf lit les droits d'un autre compte que la référence. nil : c'est la référence qui sert.
func (a *App) copyOf(id string) (*Profile, error) {
	same := id == ""
	a.st.view(func(s *State) {
		if r := s.ref(); r != nil && r.ID == id {
			same = true
		}
	})
	if same {
		return nil, nil
	}
	return a.jf.snapshot(id, true)
}

// model lit le compte modèle dans Jellyfin, ou sa dernière copie s'il a disparu.
func (a *App) model(home bool) (p *Profile, err error) {
	a.st.view(func(s *State) { p = s.ref() })
	if p == nil {
		return nil, bad("Choisis d'abord le modèle par défaut, dans les réglages.")
	}
	l, err := a.jf.users(time.Minute)
	if err != nil {
		return nil, err
	}
	if x := p.account(l); x != nil {
		return a.jf.snapshot(x.ID, home)
	}
	return p, nil
}

// adminReference choisit ou crée le compte dont les nouveaux comptes reçoivent les droits.
func (a *App) adminReference(m me, w http.ResponseWriter, r *http.Request) (any, error) {
	var q refReq
	if err := read(r, &q); err != nil {
		return nil, err
	}
	p, err := a.jf.reference(q)
	if err != nil {
		return nil, err
	}
	return nil, a.st.edit(func(s *State) error {
		s.Profiles = []*Profile{p}
		if s.user(p.ID).Name == "" {
			s.user(p.ID).Name = p.From
		}
		s.log("", "Les nouveaux comptes ont les mêmes droits que "+p.From, "Par l'administrateur "+m.Name)
		return nil
	})
}

func (a *App) adminSettings(m me, w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct {
		Values     json.RawMessage
		SMTP, Tech string // nouveaux mots de passe, vides si inchangés
		Logo       string // vide si inchangé
	}
	if err := read(r, &q); err != nil {
		return nil, err
	}
	if q.Logo != "" {
		var err error
		if q.Logo, err = cleanLogo(q.Logo); err != nil {
			return nil, err
		}
	}
	if len(q.Values) == 0 {
		q.Values = json.RawMessage("{}")
	}
	old := a.settings()
	n, err := old.merge(q.Values)
	if err != nil {
		return nil, bad(err.Error())
	}
	// Sans cela, il suffirait de changer le serveur pour se faire envoyer un mot de passe enregistré.
	if q.SMTP == "" && (n.SMTPHost != old.SMTPHost || n.IMAPHost != old.IMAPHost || n.SMTPUser != old.SMTPUser || n.SMTPPort != old.SMTPPort || n.SMTPEnc != old.SMTPEnc) {
		return nil, bad("Le serveur de messagerie change : saisis aussi son mot de passe.")
	}
	jf := n.JellyfinURL != old.JellyfinURL || n.JellyfinUser != old.JellyfinUser || q.Tech != ""
	if jf {
		if q.Tech == "" {
			return nil, bad("La liaison avec Jellyfin change : saisis aussi le mot de passe du compte technique.")
		}
		probe := newJF(&Store{key: a.st.key, s: &State{Settings: n, Secrets: map[string]string{"jellyfin": a.st.seal(q.Tech)}}})
		if _, err = probe.users(0); err != nil {
			return nil, bad("Réglages non enregistrés. " + shortErr(err))
		}
	}
	err = a.st.edit(func(s *State) error {
		s.Settings = n
		if q.Logo != "" {
			s.Logo = q.Logo
		}
		if q.SMTP != "" {
			s.Secrets["smtp"] = a.st.seal(q.SMTP)
		}
		if q.Tech != "" {
			s.Secrets["jellyfin"] = a.st.seal(q.Tech)
		}
		s.log("Sécurité", "Réglages modifiés", "Par l'administrateur "+m.Name)
		return nil
	})
	if jf && err == nil {
		a.jf.forget()
	}
	if err == nil && n.newSpan() != old.newSpan() {
		// les comptes suivent tout de suite le nouveau délai ; les mails partent ensuite, sans faire attendre la page
		a.jf.stale()
		mails, on, off := a.review(time.Now())
		a.bg.Add(1)
		go func() {
			defer a.bg.Done()
			for _, send := range mails {
				send()
			}
		}()
		note := "Dates d'expiration mises à jour."
		if on > 0 {
			note += fmt.Sprintf(" Comptes réactivés : %d.", on)
		}
		if off > 0 {
			note += fmt.Sprintf(" Comptes désactivés, délai dépassé : %d.", off)
		}
		return map[string]string{"note": note}, nil
	}
	return nil, err
}
