package main

import (
	"context"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"time"
)

func (a *App) daemon(ctx context.Context) {
	day := ""
	for {
		a.tick(time.Now())
		a.receipts(false)
		if d := time.Now().Format("20060102"); d != day {
			if _, err := a.st.backup(""); err != nil {
				logf("sauvegarde : %v", err)
			} else {
				day = d
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}

// automatic donne la date et le délai qu'un compte doit avoir selon les réglages. ok : il faut les enregistrer.
// Une date choisie à la main n'est pas touchée.
func (s *State) automatic(u JUser, now time.Time) (end *time.Time, ok bool) {
	span, x, seen := s.Settings.newSpan(), s.Users[u.ID], u.seen()
	if x == nil {
		x = &User{}
	}
	off, back := u.is("IsDisabled"), x.Cut && !u.is("IsDisabled") // back : réactivé directement dans Jellyfin
	if s.never(u) || x.Expiry != nil && x.Span == [4]int{} || off && (!x.Cut || x.Span == [4]int{}) {
		return nil, false
	}
	if !back && x.Span == span && (x.Expiry != nil || span == [4]int{}) {
		return nil, false
	}
	if span == [4]int{} {
		return nil, true // délai remis à 0 : plus d'expiration automatique
	}
	from := x.Since
	if seen != nil && (from == nil || seen.After(*from)) {
		from = seen
	}
	if from == nil || back {
		from = &now
	}
	t := addSpan(*from, span)
	return &t, true
}

// review met les dates à jour, réactive ou désactive les comptes qui doivent l'être, et rend les mails à envoyer ensuite.
func (a *App) review(now time.Time) (mails []func(), on, off int) {
	a.dates.Lock()
	defer a.dates.Unlock()
	on = a.adopt(now)
	mails, off = a.expire(now)
	return
}

// adopt applique le délai des réglages aux comptes sans date et à ceux qui suivaient un autre délai.
// Un compte désactivé par le programme est réactivé si sa nouvelle date n'est pas passée ; jamais un compte désactivé à la main.
func (a *App) adopt(now time.Time) (on int) {
	l, err := a.jf.users(5 * time.Minute)
	if err != nil {
		return // Jellyfin absent : nouvel essai au prochain passage
	}
	n, back := 0, map[string]bool{}
	a.st.view(func(s *State) {
		for _, u := range l {
			if end, ok := s.automatic(u, now); ok {
				n++
				if u.is("IsDisabled") && (end == nil || end.After(now)) {
					back[u.ID] = true
				}
			}
		}
	})
	if n == 0 {
		return
	}
	failed := map[string]bool{}
	for _, u := range l {
		if back[u.ID] {
			if err := a.jf.setDisabled(u.ID, false); err != nil {
				logf("réactivation de %s : %v", u.Name, err)
				failed[u.ID] = true // nouvel essai au prochain passage
			}
		}
	}
	a.signup.Lock() // un compte en cours de création reçoit sa propre date
	defer a.signup.Unlock()
	err = a.st.edit(func(s *State) error {
		n, on = 0, 0
		for _, u := range l {
			end, ok := s.automatic(u, now)
			if !ok || failed[u.ID] {
				continue
			}
			x := s.user(u.ID)
			off := u.is("IsDisabled") && !back[u.ID]
			if x.Since == nil && u.seen() == nil || x.Cut && !u.is("IsDisabled") { // jamais connecté, ou réactivé dans Jellyfin : le délai part d'aujourd'hui
				x.Since = &now
			}
			x.Name, x.Expiry, x.Span, x.Reminded, x.Expired, x.Cut = u.Name, end, s.Settings.newSpan(), false, off, off
			if back[u.ID] {
				s.log("Compte activé", "Compte réactivé : "+u.Name, "Par le système, nouveau délai d'expiration")
				on++
			}
			n++
		}
		if n > 0 {
			s.log("", fmt.Sprintf("Expiration automatique mise à jour pour %d compte(s)", n), "Par le système")
		}
		return nil
	})
	if err != nil {
		logf("expiration automatique : %v", err)
	}
	return
}

// tick : invitations expirées, rappels et expirations.
func (a *App) tick(now time.Time) {
	a.auth.sweep()
	a.limits.sweep()
	c := a.settings()
	gone := []*Invite{}
	var sub, body string
	a.st.view(func(s *State) {
		sub, body = s.message("InviteExpiry")
		for _, i := range s.Invites {
			if !now.Before(i.Until) {
				gone = append(gone, i)
			}
		}
	})
	if len(gone) > 0 {
		err := a.st.edit(func(s *State) error {
			l := []*Invite{}
			for _, i := range s.Invites {
				if now.Before(i.Until) {
					l = append(l, i)
				} else {
					s.log("Invitation supprimée ou expirée", "Invitation expirée : "+i.Label, "Par le système")
				}
			}
			s.Invites = l
			return nil
		})
		if err != nil {
			logf("invitations expirées : %v", err)
			return
		}
		for _, i := range gone {
			if i.NotifyExpiry {
				if err := a.mail.send(c.FromMail, sub, body, map[string]string{"code": i.Label, "time": i.Until.Local().Format("02/01/2006 15:04")}); err != nil {
					logf("avis d'expiration : %v", err)
				}
			}
		}
	}
	mails, _, _ := a.review(now)
	for _, send := range mails {
		send()
	}
	a.keep()
}

// keep garde une copie récente des droits et de l'interface à donner, au cas où leur compte serait supprimé dans Jellyfin.
func (a *App) keep() {
	l, err := a.jf.users(5 * time.Minute)
	if err != nil {
		return
	}
	home := map[string]map[string]any{} // écrans d'accueil, relus toutes les dix minutes
	if time.Since(a.homeAt) > 10*time.Minute {
		a.homeAt = time.Now()
		ids := map[string]bool{}
		a.st.view(func(s *State) {
			ps := []*Profile{s.ref()}
			for _, i := range s.Invites {
				ps = append(ps, i.Copy)
			}
			for _, p := range ps {
				if p != nil {
					if u := p.account(l); u != nil {
						ids[u.ID] = true
					}
				}
			}
		})
		for id := range ids {
			var d map[string]any
			if a.jf.call("GET", displayPath(id), nil, &d) == nil {
				home[id] = d
			}
		}
	}
	fresh := func(p *Profile) *Profile {
		if p == nil {
			return nil
		}
		u := p.account(l)
		if u == nil {
			return nil
		}
		d := p.Display
		if x := home[u.ID]; len(x) > 0 {
			d = x
		}
		if reflect.DeepEqual(p.Display, d) && p.ID == u.ID && p.From == u.Name && reflect.DeepEqual(p.Policy, u.Policy) && reflect.DeepEqual(p.Configuration, u.Config) {
			return nil
		}
		c := *p
		c.ID, c.From, c.Policy, c.Configuration, c.Display = u.ID, u.Name, maps.Clone(u.Policy), maps.Clone(u.Config), d
		return &c
	}
	update := func(s *State) (n int) {
		if c := fresh(s.ref()); c != nil {
			s.Profiles = []*Profile{c}
			n++
		}
		for _, i := range s.Invites {
			if c := fresh(i.Copy); c != nil {
				i.Copy = c
				n++
			}
		}
		return
	}
	old := false
	a.st.view(func(s *State) {
		old = fresh(s.ref()) != nil || slices.ContainsFunc(s.Invites, func(i *Invite) bool { return fresh(i.Copy) != nil })
	})
	if old {
		if err := a.st.edit(func(s *State) error { update(s); return nil }); err != nil {
			logf("droits de référence : %v", err)
		}
	}
}

// expire désactive les comptes arrivés à échéance et prépare les mails d'expiration et de rappel.
func (a *App) expire(now time.Time) (mails []func(), cut int) {
	c := a.settings()
	due := map[string]User{}
	a.st.view(func(s *State) {
		for id, u := range s.Users {
			if u.Expiry != nil && !u.Expired && (now.After(*u.Expiry) || !u.Reminded && c.ReminderDays > 0 && now.After(u.Expiry.AddDate(0, 0, -c.ReminderDays))) {
				due[id] = *u
			}
		}
	})
	if len(due) == 0 {
		return
	}
	l, err := a.jf.users(0)
	if err != nil {
		logf("expirations : %v", err)
		return
	}
	for _, u := range l {
		x, ok := due[u.ID]
		if !ok {
			continue
		}
		never := false
		a.st.view(func(s *State) { never = s.never(u) })
		if never { // date annulée, pour ne pas désactiver le compte s'il cesse un jour d'être administrateur ou modèle
			a.st.edit(func(s *State) error {
				s.user(u.ID).Expiry, s.user(u.ID).Span = nil, [4]int{}
				return nil
			})
			continue
		}
		if e := x.end(u); e.After(*x.Expiry) { // le compte a servi : le délai repart de sa dernière activité
			a.st.edit(func(s *State) error {
				s.user(u.ID).Expiry, s.user(u.ID).Reminded = e, false
				return nil
			})
			continue // rappel ou expiration éventuels au prochain passage, une minute plus tard
		}
		if now.After(*x.Expiry) {
			if !u.is("IsDisabled") {
				if err = a.jf.setDisabled(u.ID, true); err != nil {
					logf("expiration de %s : %v", u.Name, err)
					continue
				}
				a.auth.closeUser(u.ID, "")
			}
			by := !u.is("IsDisabled") // déjà désactivé à la main : il le reste, quel que soit le délai
			a.st.edit(func(s *State) error {
				x := s.user(u.ID)
				x.Expired, x.Cut = true, by
				if by {
					s.log("Compte désactivé", "Compte expiré : "+u.Name, "Par le système")
				}
				return nil
			})
			if by {
				cut++
			}
			if c.ExpiryMail && by {
				mails = append(mails, func() { logf("expiration de %s : %s", u.Name, a.note(u, "UserExpired", "", nil)) })
			}
			continue
		}
		if err = a.st.edit(func(s *State) error { s.user(u.ID).Reminded = true; return nil }); err != nil {
			continue
		}
		if !u.is("IsDisabled") {
			v := map[string]string{"expiresIn": span(x.Expiry.Sub(now))}
			when(v, *x.Expiry)
			mails = append(mails, func() { logf("rappel d'expiration de %s : %s", u.Name, a.note(u, "ExpiryReminder", "", v)) })
		}
	}
	return
}
