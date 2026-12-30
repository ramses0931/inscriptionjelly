package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gomarkdown/markdown"

	"inscriptions/jfago"
)

// Reprise de jfa-go : la base est copiée avant lecture, l'original n'est jamais ouvert.

func readINI(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, sec := map[string]string{}, ""
	for _, l := range strings.Split(strings.TrimPrefix(string(b), "\ufeff"), "\n") {
		l = strings.TrimSpace(l)
		if l == "" || l[0] == ';' || l[0] == '#' {
			continue
		}
		if l[0] == '[' && l[len(l)-1] == ']' {
			sec = l[1 : len(l)-1]
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		for _, q := range []string{`"""`, "`", `"`} {
			if len(v) >= 2*len(q) && strings.HasPrefix(v, q) && strings.HasSuffix(v, q) {
				v = v[len(q) : len(v)-len(q)]
				break
			}
		}
		c[sec+"."+strings.TrimSpace(k)] = v
	}
	return c, nil
}

func copyDir(from, to string) error {
	l, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, f := range l {
		if f.IsDir() || f.Name() == "LOCK" {
			continue
		}
		r, err := os.Open(filepath.Join(from, f.Name()))
		if err != nil {
			return err
		}
		w, err := os.OpenFile(filepath.Join(to, f.Name()), os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			_, err = io.Copy(w, r)
			if e := w.Close(); err == nil {
				err = e
			}
		}
		r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func markdownHTML(src string) string {
	return cleanRich(string(markdown.ToHTML([]byte(strings.ReplaceAll(src, "\r", "")), nil, nil)))
}

func toMap(v any) map[string]any {
	m := map[string]any{}
	b, err := json.Marshal(v)
	if err == nil {
		json.Unmarshal(b, &m)
	}
	return m
}

func importSettings(c map[string]string) (Settings, error) {
	num := func(k string, d int) int {
		if n, err := strconv.Atoi(c[k]); err == nil {
			return n
		}
		return d
	}
	or := func(l ...string) string {
		for _, v := range l {
			if v != "" {
				return v
			}
		}
		return ""
	}
	s := Settings{
		ServerName: or(c["jellyfin.substitute_jellyfin_strings"], "Jellyfin"), PublicURL: or(c["ui.jfa_url"], c["invite_emails.url_base"]),
		HelpText: c["ui.help_message"], SuccessText: c["ui.success_message"], SessionMinutes: 30,
		JellyfinURL: c["jellyfin.server"], JellyfinPublic: or(c["jellyfin.public_server"], c["jellyfin.server"]), JellyfinUser: c["jellyfin.username"],
		SMTPHost: c["smtp.server"], SMTPPort: num("smtp.port", 465), SMTPUser: or(c["smtp.username"], c["email.address"]), Hello: c["smtp.hello_hostname"],
		FromMail: c["email.address"], FromName: c["email.from"], Footer: c["messages.message"],
		PwMin: max(8, num("password_validation.min_length", 8)), PwUpper: num("password_validation.upper", 0), PwLower: num("password_validation.lower", 0), PwNumber: num("password_validation.number", 0), PwSpecial: num("password_validation.special", 0),
		Welcome: c["welcome_email.enabled"] == "true", ExpiryMail: c["user_expiry.send_email"] == "true", ReminderDays: 3, NewYears: 1, Subjects: map[string]string{},
	}
	s.SMTPEnc = "ssl"
	if c["smtp.encryption"] == "starttls" {
		s.SMTPEnc = "starttls"
	}
	if !strings.Contains(s.Hello, ".") {
		s.Hello = ""
	}
	for k, v := range map[string]string{"InviteEmail": "invite_emails.subject", "PasswordReset": "password_resets.subject", "WelcomeEmail": "welcome_email.subject", "UserExpired": "user_expiry.subject", "UserDisabled": "disable_enable.subject_disabled", "UserEnabled": "disable_enable.subject_enabled", "UserDeleted": "deletion.subject"} {
		if c[v] != "" {
			s.Subjects[k] = c[v]
		}
	}
	return s.merge(json.RawMessage("{}"))
}

func importJfa(st *Store, src string) error {
	c, err := readINI(filepath.Join(src, "config.ini"))
	if err != nil {
		return fmt.Errorf("config.ini de jfa-go introuvable dans %s : %w", src, err)
	}
	set, err := importSettings(c)
	if err != nil {
		return fmt.Errorf("réglages de jfa-go : %w", err)
	}
	tmp, err := os.MkdirTemp(st.dir, "import-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err = copyDir(filepath.Join(src, "db"), tmp); err != nil {
		return fmt.Errorf("base de jfa-go illisible : %w", err)
	}
	d, err := jfago.Read(tmp)
	if err != nil {
		return fmt.Errorf("base de jfa-go illisible : %w", err)
	}

	s := &State{Version: 1, Users: map[string]*User{}, Messages: map[string]string{}, Settings: set, Secrets: map[string]string{"jellyfin": st.seal(c["jellyfin.password"]), "smtp": st.seal(c["smtp.password"])}}
	// Il faut les comptes réels de Jellyfin pour ne reprendre que les fiches encore utiles.
	probe := &Store{dir: st.dir, key: st.key, s: s}
	list, err := newJF(probe).users(0)
	if err != nil {
		return err
	}
	convert(s, d, list)
	return st.init(s)
}

func convert(s *State, d *jfago.Data, list []JUser) {
	names := map[string]string{}
	for _, a := range d.Activity {
		if a.Type <= 1 && a.Value != "" {
			names[a.UserID] = a.Value
		}
	}
	real := map[string]bool{}
	for _, u := range list {
		names[u.ID], real[u.ID] = u.Name, true
		s.user(u.ID).Name = u.Name
	}
	kept, orphans := 0, 0
	admins := []string{}
	for _, e := range d.Emails {
		if !real[e.JellyfinID] {
			orphans++
			continue
		}
		kept++
		u := s.user(e.JellyfinID)
		u.Mail, u.Label, u.Contact, u.Admin = strings.TrimSpace(e.Addr), e.Label, e.Contact, e.Admin
		if e.Admin {
			admins = append(admins, u.Name)
		}
	}
	for _, e := range d.Expiries {
		if real[e.JellyfinID] && !e.Expiry.IsZero() {
			t := e.Expiry
			s.user(e.JellyfinID).Expiry = &t
		}
	}
	for _, p := range d.Profiles {
		n := &Profile{Name: p.Name, Default: p.Default, Libraries: p.LibraryAccess, From: p.FromUser, Policy: toMap(p.Policy), Configuration: toMap(p.Configuration)}
		if p.Homescreen {
			n.Display = p.Displayprefs
		}
		s.Profiles = append(s.Profiles, n)
	}
	if len(s.Profiles) > 0 && !slices.ContainsFunc(s.Profiles, func(p *Profile) bool { return p.Default }) {
		s.Profiles[0].Default = true
	}
	invites := 0
	for _, i := range d.Invites {
		if i.IsReferral || !i.ValidTill.After(time.Now()) || (!i.NoLimit && i.RemainingUses <= 0) {
			continue
		}
		n := &Invite{ID: token(), Label: i.Label, Created: i.Created, Until: i.ValidTill, Used: len(i.UsedBy), Profile: i.Profile, UserLabel: i.UserLabel, Links: []Link{{Code: i.Code}}}
		if n.Label == "" {
			n.Label = i.Code
		}
		if !i.NoLimit {
			n.Max = i.RemainingUses + n.Used
		}
		if i.UserExpiry {
			n.Account = [4]int{i.UserMonths, i.UserDays, i.UserHours, i.UserMinutes}
		}
		for _, x := range i.UsedBy {
			if len(x) > 0 {
				n.UsedBy = append(n.UsedBy, Use{Name: x[0]})
			}
		}
		s.Invites = append(s.Invites, n)
		invites++
	}
	msgs := 0
	for _, m := range d.Content {
		if msgOf(m.Name) != nil && m.Enabled && strings.TrimSpace(m.Content) != "" {
			s.Messages[m.Name] = markdownHTML(m.Content)
			msgs++
		}
	}
	for _, t := range d.Templates {
		s.Templates = append(s.Templates, &Template{Name: t.Name, Subject: t.Subject, HTML: markdownHTML(t.Message)})
	}
	kinds := [][2]string{{"Création de compte", "Compte créé : "}, {"Suppression de compte", "Compte supprimé : "}, {"Compte désactivé", "Compte désactivé : "}, {"Compte activé", "Compte réactivé : "}, {"", "Contact lié : "}, {"", "Contact délié : "}, {"Mot de passe changé", "Mot de passe changé : "}, {"Réinitialisation du mot de passe", "Mot de passe réinitialisé : "}, {"Invitation créée", "Invitation créée : "}, {"Invitation supprimée ou expirée", "Invitation supprimée ou expirée : "}}
	who := func(id string) string {
		if names[id] != "" {
			return names[id]
		}
		if id == "" {
			return "inconnu"
		}
		return "compte " + id[:min(8, len(id))]
	}
	sort.Slice(d.Activity, func(i, j int) bool { return d.Activity[i].Time.After(d.Activity[j].Time) })
	for _, a := range d.Activity {
		k := [2]string{"", "Activité : "}
		if a.Type >= 0 && a.Type < len(kinds) {
			k = kinds[a.Type]
		}
		t := k[1] + who(a.UserID)
		if a.Type >= 8 {
			t = k[1] + a.Value
		}
		by := "Par jfa-go"
		switch a.SourceType {
		case 0:
			by = "Par l'utilisateur " + who(a.Source)
		case 1:
			by = "Par l'administrateur " + who(a.Source)
		case 2:
			by = "Par une invitation"
		}
		s.Activity = append(s.Activity, Activity{token(), k[0], t, by, a.Time})
	}
	noMail := 0
	for _, u := range s.Users {
		if u.Mail == "" {
			noMail++
		}
	}
	s.Report = []string{
		fmt.Sprintf("%d comptes trouvés dans Jellyfin, %d fiches jfa-go reprises", len(list), kept),
		fmt.Sprintf("%d fiches ignorées, car leur compte n'existe plus dans Jellyfin", orphans),
		fmt.Sprintf("%d comptes sans adresse mail", noMail),
		fmt.Sprintf("%d profils, %d messages personnalisés, %d modèles d'annonce, %d invitations en cours, %d activités", len(s.Profiles), msgs, len(s.Templates), invites, len(s.Activity)),
		"Accès à l'administration donné dans jfa-go : " + or(strings.Join(admins, ", "), "personne"),
	}
	s.normalize()
	s.log("Système", "Données de jfa-go reprises", "Par le système")
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
