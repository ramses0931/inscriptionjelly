package main

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

func plural(n int, w string) string {
	if n > 1 {
		return fmt.Sprintf("%d %ss", n, w)
	}
	return fmt.Sprintf("%d %s", n, w)
}

func rules(c Settings) []map[string]any {
	out := []map[string]any{}
	add := func(n int, one, many, re string) {
		if n > 0 {
			t := many
			if n == 1 {
				t = one
			}
			out = append(out, map[string]any{"text": fmt.Sprintf("%d %s", n, t), "n": n, "re": re})
		}
	}
	add(c.PwMin, "caractère", "caractères", `.`)
	add(c.PwUpper, "majuscule", "majuscules", `\p{Lu}`)
	add(c.PwLower, "minuscule", "minuscules", `\p{Ll}`)
	add(c.PwNumber, "chiffre", "chiffres", `\p{Nd}`)
	add(c.PwSpecial, "caractère spécial", "caractères spéciaux", `[^\p{L}\p{Nd}\s]`)
	return out
}

func (i *Invite) open() bool {
	return time.Now().Before(i.Until) && (i.Max == 0 || i.Used < i.Max)
}

func (s *State) byCode(code string) (*Invite, *Link) {
	if len(code) < 8 {
		return nil, nil
	}
	for _, i := range s.Invites {
		for k := range i.Links {
			if i.Links[k].Code == code && i.open() {
				return i, &i.Links[k]
			}
		}
	}
	return nil, nil
}

func (a *App) publicRoutes(m *http.ServeMux) {
	m.HandleFunc("GET /api/info", a.api(func(w http.ResponseWriter, r *http.Request) (any, error) {
		c := a.settings()
		out := map[string]any{"name": c.ServerName, "rules": rules(c)}
		a.st.view(func(s *State) {
			out["loginCard"] = renderRich(s.Messages["UserLogin"], c.vars(nil))
		})
		return out, nil
	}))

	m.HandleFunc("POST /api/login", a.api(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var q struct{ Name, Password string }
		if err := read(r, &q); err != nil {
			return nil, err
		}
		if len(q.Name) > 100 || len(q.Password) > 500 {
			return nil, bad("Identifiant ou mot de passe trop long.")
		}
		u, err := a.login(r, q.Name, q.Password)
		if err != nil {
			return nil, err
		}
		if !a.isAdmin(u) {
			return nil, httpErr{403, "Ce logiciel est réservé aux administrateurs. Pour regarder tes films et séries, ouvre Jellyfin."}
		}
		a.auth.open(w, r, u.ID)
		return map[string]any{"admin": true}, nil
	}))

	m.HandleFunc("POST /api/logout", a.api(func(w http.ResponseWriter, r *http.Request) (any, error) {
		if _, k := a.auth.get(r, 12*time.Hour); k != "" {
			a.auth.close(k)
		}
		http.SetCookie(w, &http.Cookie{Name: cookieName, Path: "/", MaxAge: -1, HttpOnly: true, SameSite: http.SameSiteStrictMode})
		return nil, nil
	}))

	m.HandleFunc("GET /api/me", a.api(func(w http.ResponseWriter, r *http.Request) (any, error) {
		u, err := a.session(r)
		if err != nil {
			return nil, err
		}
		out := map[string]any{"name": u.Name, "admin": u.admin}
		a.st.view(func(s *State) {
			c := User{Contact: true}
			if x := s.Users[u.ID]; x != nil {
				c = *x
			}
			if s.never(u.JUser) {
				c.Expiry = nil
			}
			out["mail"], out["contact"], out["expiry"] = c.Mail, c.Contact, c.end(u.JUser)
			out["sliding"] = c.Span != [4]int{}
			out["jellyfin"], out["rules"], out["server"] = s.Settings.JellyfinPublic, rules(s.Settings), s.Settings.ServerName
			out["card"] = renderRich(s.Messages["UserPage"], s.Settings.vars(map[string]string{"username": u.Name}))
		})
		return out, nil
	}))

	m.HandleFunc("POST /api/me/password", a.api(func(w http.ResponseWriter, r *http.Request) (any, error) {
		u, err := a.session(r)
		if err != nil {
			return nil, err
		}
		var q struct{ Current, Password string }
		if err = read(r, &q); err != nil {
			return nil, err
		}
		if err = a.settings().checkPassword(q.Password); err != nil {
			return nil, bad(err.Error())
		}
		if _, err = a.login(r, u.Name, q.Current); err != nil {
			return nil, err
		}
		if err = a.changePassword(u.JUser, q.Current, q.Password); err != nil {
			return nil, err
		}
		a.auth.closeUser(u.ID, u.key)
		a.log("Mot de passe changé", "Mot de passe changé : "+u.Name, "Par l'utilisateur "+u.Name)
		return nil, nil
	}))

	m.HandleFunc("POST /api/me/mail", a.api(func(w http.ResponseWriter, r *http.Request) (any, error) {
		u, err := a.session(r)
		if err != nil {
			return nil, err
		}
		var q struct {
			Current, Mail string
			Contact       bool
		}
		if err = read(r, &q); err != nil {
			return nil, err
		}
		q.Mail = strings.TrimSpace(q.Mail)
		if !validMail(q.Mail) {
			return nil, bad("Écris une adresse mail valide.")
		}
		old := ""
		a.st.view(func(s *State) {
			if x := s.Users[u.ID]; x != nil {
				old = x.Mail
			}
		})
		if q.Mail != old { // l'adresse sert à réinitialiser le mot de passe
			if _, err = a.login(r, u.Name, q.Current); err != nil {
				return nil, err
			}
		}
		return nil, a.st.edit(func(s *State) error {
			x := s.user(u.ID)
			x.Name, x.Mail, x.Contact = u.Name, q.Mail, q.Contact
			if q.Mail != old {
				s.dropResets(u.ID)
				s.log("", "Adresse mail changée : "+u.Name, "Par l'utilisateur "+u.Name)
			}
			return nil
		})
	}))

	m.HandleFunc("POST /api/forgot", a.api(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var q struct{ Name string }
		if err := read(r, &q); err != nil {
			return nil, err
		}
		q.Name = strings.TrimSpace(q.Name)
		if q.Name == "" || len(q.Name) > 254 {
			return nil, bad("Écris ton identifiant ou ton adresse mail.")
		}
		if !a.limits.ok("oubli:"+clientIP(r), 5) {
			return nil, httpErr{429, "Trop de demandes. Réessaie dans une heure."}
		}
		a.bg.Add(1) // réponse immédiate et toujours identique : elle ne dit pas si le compte existe
		go func() {
			defer a.bg.Done()
			l, err := a.jf.users(time.Minute)
			if err != nil {
				logf("mot de passe oublié : %v", err)
				return
			}
			for _, u := range l {
				mail := ""
				a.st.view(func(s *State) {
					if x := s.Users[u.ID]; x != nil {
						mail = x.Mail
					}
				})
				if !(strings.EqualFold(u.Name, q.Name) || mail != "" && strings.EqualFold(mail, q.Name)) || u.is("IsDisabled") || mail == "" || !a.limits.ok("oubli-compte:"+u.ID, 3) {
					continue
				}
				if err := a.sendReset(u, 30*time.Minute); err != nil {
					logf("mot de passe oublié : %v", err)
				}
			}
		}()
		return nil, nil
	}))

	m.HandleFunc("POST /api/reset", a.api(func(w http.ResponseWriter, r *http.Request) (any, error) {
		var q struct{ Token, Password string }
		if err := read(r, &q); err != nil {
			return nil, err
		}
		if err := a.settings().checkPassword(q.Password); err != nil {
			return nil, bad(err.Error())
		}
		if !a.limits.ok("lien:"+clientIP(r), 20) {
			return nil, httpErr{429, "Trop de demandes. Réessaie dans une heure."}
		}
		id, h := "", hash(q.Token)
		var kept Reset
		err := a.st.edit(func(s *State) error { // le lien est consommé avant le changement : il ne sert qu'une fois
			for _, x := range s.Resets {
				if x.Hash == h && time.Now().Before(x.Until) {
					id, kept = x.User, x
				}
			}
			if id == "" {
				return bad("Ce lien n'est plus valable. Demande-en un nouveau.")
			}
			s.dropResets(id)
			return nil
		})
		if err != nil {
			return nil, err
		}
		u, err := a.jf.user(id, 0)
		if err == nil {
			if u.is("IsDisabled") {
				return nil, bad("Ce compte est désactivé.")
			}
			err = a.changePassword(u, "", q.Password)
		}
		if err != nil {
			a.st.edit(func(s *State) error { s.Resets = append(s.Resets, kept); return nil }) // Jellyfin n'a rien changé : le lien reste utilisable
			return nil, err
		}
		a.auth.closeUser(id, "")
		a.log("Réinitialisation du mot de passe", "Mot de passe réinitialisé : "+u.Name, "Par l'utilisateur "+u.Name)
		return map[string]string{"jellyfin": a.settings().JellyfinPublic}, nil
	}))

	m.HandleFunc("GET /api/invite/{code}", a.api(func(w http.ResponseWriter, r *http.Request) (any, error) {
		out := map[string]any{}
		a.st.view(func(s *State) {
			i, l := s.byCode(r.PathValue("code"))
			if i == nil {
				return
			}
			out = map[string]any{"server": s.Settings.ServerName, "mail": l.Mail, "help": s.Settings.HelpText, "rules": rules(s.Settings), "card": renderRich(s.Messages["PreSignupCard"], s.Settings.vars(map[string]string{"profile": ""}))}
			if t := s.Settings.newExpiry(time.Now(), i.Account); t != nil {
				out["expiry"], out["sliding"] = t, i.Account == [4]int{}
			}
		})
		if len(out) == 0 {
			if !a.limits.ok("invitation:"+clientIP(r), 30) {
				return nil, httpErr{429, "Trop de demandes. Réessaie dans une heure."}
			}
			return nil, httpErr{404, "Cette invitation n'existe pas, a expiré ou a déjà été utilisée."}
		}
		return out, nil
	}))

	m.HandleFunc("POST /api/signup", a.api(a.doSignup))
}

func (s *State) dropResets(id string) {
	keep := []Reset{}
	for _, x := range s.Resets {
		if x.User != id && time.Now().Before(x.Until) {
			keep = append(keep, x)
		}
	}
	s.Resets = keep
}

// changePassword : si c'est le compte technique, le nouveau mot de passe est aussi enregistré ici.
func (a *App) changePassword(u JUser, cur, pw string) error {
	if u.ID == a.jf.technical() {
		if cur == "" {
			cur = a.st.secret("jellyfin")
		}
		if err := a.jf.setPassword(u.ID, cur, pw); err != nil {
			return err
		}
		defer a.jf.forget()
		return a.st.edit(func(s *State) error { s.Secrets["jellyfin"] = a.st.seal(pw); return nil })
	}
	return a.jf.setPassword(u.ID, "", pw)
}

func (a *App) sendReset(u JUser, d time.Duration) error {
	t := token() + token()
	var mail, sub, body, base string
	err := a.st.edit(func(s *State) error {
		mail = s.user(u.ID).Mail
		if mail == "" {
			return bad("Ce compte n'a pas d'adresse mail.")
		}
		s.dropResets(u.ID)
		s.Resets = append(s.Resets, Reset{hash(t), u.ID, time.Now().Add(d)})
		sub, body = s.message("PasswordReset")
		base = s.Settings.PublicURL
		return nil
	})
	if err != nil {
		return err
	}
	v := map[string]string{"username": u.Name, "pin": base + "/reinitialiser#" + t, "expiresInMinutes": plural(int(d.Minutes()), "minute")}
	when(v, time.Now().Add(d))
	return a.mail.send(mail, sub, body, v)
}

func when(v map[string]string, t time.Time) {
	v["date"], v["time"] = t.Local().Format("02/01/2006"), t.Local().Format("15:04")
}

func addSpan(t time.Time, d [4]int) time.Time {
	return t.AddDate(0, d[0], d[1]).Add(time.Duration(d[2])*time.Hour + time.Duration(d[3])*time.Minute)
}

// newAccount crée le compte dans Jellyfin avec les droits d'un autre : own, ou le compte modèle si own est nil.
// Ils sont relus dans Jellyfin à ce moment-là. En cas d'échec, le compte à moitié créé est retiré.
func (a *App) newAccount(name, pw string, own *Profile) (JUser, error) {
	l, err := a.jf.users(0)
	if err != nil {
		return JUser{}, err
	}
	for _, u := range l {
		if strings.EqualFold(u.Name, name) {
			return JUser{}, bad("Ce nom d'utilisateur est déjà pris.")
		}
	}
	p := own
	if p == nil {
		a.st.view(func(s *State) { p = s.ref() })
	}
	if p == nil { // jamais de compte avec tous les droits de Jellyfin par oubli
		return JUser{}, bad("Les droits des nouveaux comptes ne sont pas encore choisis. L'administrateur doit le faire dans les réglages.")
	}
	if u := p.account(l); u != nil {
		if p, err = a.jf.snapshot(u.ID, true); err != nil {
			return JUser{}, err
		}
	}
	u, err := a.jf.create(name, pw)
	if err != nil {
		return JUser{}, err
	}
	if err = a.jf.apply(u.ID, p, true, true); err != nil {
		if e := a.jf.delete(u.ID); e != nil {
			logf("compte %s incomplet et non retiré : %v", name, e)
		}
		return JUser{}, err
	}
	return u, nil
}

func (a *App) doSignup(w http.ResponseWriter, r *http.Request) (any, error) {
	var q struct{ Code, Name, Mail, Password string }
	if err := read(r, &q); err != nil {
		return nil, err
	}
	if !a.limits.ok("inscription:"+clientIP(r), 20) {
		return nil, httpErr{429, "Trop d'essais. Réessaie dans une heure."}
	}
	q.Name, q.Mail = strings.TrimSpace(q.Name), strings.TrimSpace(q.Mail)
	a.signup.Lock()
	defer a.signup.Unlock()
	var inv Invite
	var link Link
	a.st.view(func(s *State) {
		if i, l := s.byCode(q.Code); i != nil {
			inv, link = *i, *l
		}
	})
	if inv.ID == "" {
		return nil, httpErr{404, "Cette invitation n'existe pas, a expiré ou a déjà été utilisée."}
	}
	if link.Mail != "" {
		q.Mail = link.Mail
	}
	if !nameRe.MatchString(q.Name) {
		return nil, bad("Ce nom d'utilisateur n'est pas valide : utilise des lettres, des chiffres, des espaces ou - _ . @ +.")
	}
	if !validMail(q.Mail) {
		return nil, bad("Écris une adresse mail valide.")
	}
	c := a.settings()
	if err := c.checkPassword(q.Password); err != nil {
		return nil, bad(err.Error())
	}
	u, err := a.newAccount(q.Name, q.Password, inv.Copy)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	var exp *time.Time
	var card, wsub, wbody, asub, abody string
	err = a.st.edit(func(s *State) error {
		var span [4]int
		if !s.never(u) {
			exp = s.Settings.newExpiry(now, inv.Account)
			if inv.Account == [4]int{} {
				span = s.Settings.newSpan()
			}
		}
		x := s.user(u.ID)
		*x = User{Name: u.Name, Mail: q.Mail, Label: inv.UserLabel, Contact: true, Expiry: exp, Span: span, Since: &now}
		s.log("Création de compte", "Compte créé : "+u.Name, "Avec l'invitation "+inv.Label)
		for k, i := range s.Invites {
			if i.ID != inv.ID {
				continue
			}
			i.Used++
			i.UsedBy = append(i.UsedBy, Use{u.Name, now})
			if link.Mail != "" { // le lien envoyé à une personne ne sert qu'une fois
				l := []Link{}
				for _, y := range i.Links {
					if y.Code != link.Code {
						l = append(l, y)
					}
				}
				i.Links = l
			}
			if !i.open() {
				s.Invites = append(s.Invites[:k:k], s.Invites[k+1:]...)
				s.log("Invitation supprimée ou expirée", "Invitation entièrement utilisée : "+inv.Label, "Par le système")
			}
			break
		}
		card = renderRich(s.Messages["PostSignupCard"], c.vars(map[string]string{"username": u.Name}))
		wsub, wbody = s.message("WelcomeEmail")
		asub, abody = s.message("UserCreated")
		return nil
	})
	if err != nil {
		if e := a.jf.delete(u.ID); e != nil {
			logf("compte %s non retiré : %v", u.Name, e)
		}
		return nil, err
	}
	a.bg.Add(1)
	go func() {
		defer a.bg.Done()
		if c.Welcome {
			if err := a.mail.send(q.Mail, wsub, wbody, a.welcomeVars(u.Name, exp, inv.Account == [4]int{})); err != nil {
				a.log("", "Mail de bienvenue non envoyé à "+u.Name+" : "+shortErr(err), "Par le système")
			}
		}
		if inv.NotifyCreate {
			a.mail.send(c.FromMail, asub, abody, map[string]string{"name": u.Name, "address": q.Mail, "code": inv.Label, "time": now.Local().Format("02/01/2006 15:04")})
		}
	}()
	return map[string]any{"jellyfin": c.JellyfinPublic, "text": c.SuccessText, "card": card, "welcome": c.Welcome}, nil
}

func (a *App) welcomeVars(name string, exp *time.Time, sliding bool) map[string]string {
	v := map[string]string{"username": name, "jellyfinURL": a.settings().JellyfinPublic, "yourAccountWillExpire": ""}
	if exp != nil {
		v["yourAccountWillExpire"] = "Ton compte expirera le " + exp.Local().Format("02/01/2006 15:04") + "."
		if sliding {
			v["yourAccountWillExpire"] = "Sans activité, ton compte expirera le " + exp.Local().Format("02/01/2006") + ". Cette date est repoussée à chaque utilisation."
		}
	}
	return v
}
