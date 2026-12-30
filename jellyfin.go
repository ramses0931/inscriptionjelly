package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Client Jellyfin. Les actions passent par le compte technique ; les mots de passe des utilisateurs ne sont que vérifiés.

type JF struct {
	mu     sync.Mutex
	st     *Store
	token  string
	who    string // identifiant du compte technique
	cache  []JUser
	at     time.Time
	fold   []folder // bibliothèques
	foldAt time.Time
	client *http.Client
}

type JUser struct {
	ID       string         `json:"Id"`
	Name     string         `json:"Name"`
	Activity *time.Time     `json:"LastActivityDate"`
	Login    *time.Time     `json:"LastLoginDate"`
	Policy   map[string]any `json:"Policy"`
	Config   map[string]any `json:"Configuration"`
}

// seen donne la dernière activité connue de Jellyfin.
func (u JUser) seen() *time.Time {
	t := u.Activity
	if t == nil || u.Login != nil && u.Login.After(*t) {
		t = u.Login
	}
	if t != nil && t.Year() < 1971 {
		return nil
	}
	return t
}

func (u JUser) is(k string) bool { b, _ := u.Policy[k].(bool); return b }

var errAuth = errors.New("identifiant ou mot de passe incorrect")

type jfError struct {
	code int
	msg  string
}

func (e jfError) Error() string { return fmt.Sprintf("Jellyfin a répondu %d %s", e.code, e.msg) }

func newJF(st *Store) *JF { return &JF{st: st, client: &http.Client{Timeout: 25 * time.Second}} }

func (j *JF) base() (u string) {
	j.st.view(func(s *State) { u = strings.TrimRight(s.Settings.JellyfinURL, "/") })
	return u
}

func (j *JF) raw(method, path, tok, device string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	q, err := http.NewRequest(method, j.base()+path, body)
	if err != nil {
		return err
	}
	h := `MediaBrowser Client="Inscriptions", Device="Inscriptions", DeviceId="` + device + `", Version="` + version + `"`
	if tok != "" {
		h += `, Token="` + tok + `"`
	}
	q.Header.Set("Authorization", h)
	if in != nil {
		q.Header.Set("Content-Type", "application/json")
	}
	r, err := j.client.Do(q)
	if err != nil {
		return fmt.Errorf("Jellyfin ne répond pas : %w", err)
	}
	defer r.Body.Close()
	b, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		return err
	}
	if r.StatusCode >= 300 {
		m := strings.TrimSpace(string(b))
		if len(m) > 160 {
			m = m[:160]
		}
		return jfError{r.StatusCode, m}
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

type authAnswer struct {
	User        JUser
	AccessToken string
}

func (j *JF) auth(name, pw, device string) (a authAnswer, err error) {
	err = j.raw("POST", "/Users/AuthenticateByName", "", device, map[string]string{"Username": name, "Pw": pw}, &a)
	var e jfError
	if errors.As(err, &e) && (e.code == 401 || e.code == 403) {
		err = errAuth
	}
	return a, err
}

// check vérifie un mot de passe puis ferme aussitôt la session ouverte dans Jellyfin.
func (j *JF) check(name, pw string) (JUser, error) {
	if pw == "" {
		return JUser{}, errAuth // un compte Jellyfin sans mot de passe n'ouvre pas de session ici
	}
	d := "inscriptions-" + token()
	a, err := j.auth(name, pw, d)
	if err != nil {
		return JUser{}, err
	}
	if e := j.raw("POST", "/Sessions/Logout", a.AccessToken, d, nil, nil); e != nil {
		logf("fermeture de session Jellyfin : %v", e)
	}
	return a.User, nil
}

func (j *JF) login() error {
	var name string
	j.st.view(func(s *State) { name = s.Settings.JellyfinUser })
	a, err := j.auth(name, j.st.secret("jellyfin"), "inscriptions-service")
	if err == errAuth {
		return errors.New("Jellyfin refuse le compte technique : vérifie son identifiant et son mot de passe dans les réglages")
	}
	if err != nil {
		return err
	}
	if !a.User.is("IsAdministrator") {
		return errors.New("le compte technique n'est pas administrateur de Jellyfin")
	}
	j.token, j.who = a.AccessToken, a.User.ID
	return nil
}

// call : appel avec le compte technique, reconnecté une fois si sa session a expiré.
func (j *JF) call(method, path string, in, out any) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	fresh := false
	if j.token == "" {
		if err := j.login(); err != nil {
			return err
		}
		fresh = true
	}
	err := j.raw(method, path, j.token, "inscriptions-service", in, out)
	var e jfError
	if errors.As(err, &e) && e.code == 401 && !fresh {
		j.token = ""
		if err = j.login(); err == nil {
			err = j.raw(method, path, j.token, "inscriptions-service", in, out)
		}
	}
	return err
}

func (j *JF) forget() { j.mu.Lock(); j.token = ""; j.at = time.Time{}; j.mu.Unlock() }
func (j *JF) stale()  { j.mu.Lock(); j.at = time.Time{}; j.mu.Unlock() }
func (j *JF) technical() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.who
}

func (j *JF) users(maxAge time.Duration) ([]JUser, error) {
	j.mu.Lock()
	if time.Since(j.at) < maxAge {
		defer j.mu.Unlock()
		return j.cache, nil
	}
	j.mu.Unlock()
	l := []JUser{}
	if err := j.call("GET", "/Users", nil, &l); err != nil {
		return nil, err
	}
	j.mu.Lock()
	j.cache, j.at = l, time.Now()
	j.mu.Unlock()
	return l, nil
}

func (j *JF) user(id string, maxAge time.Duration) (JUser, error) {
	l, err := j.users(maxAge)
	if err != nil {
		return JUser{}, err
	}
	for _, u := range l {
		if u.ID == id {
			return u, nil
		}
	}
	return JUser{}, errors.New("ce compte n'existe plus dans Jellyfin")
}

func (j *JF) create(name, pw string) (u JUser, err error) {
	defer j.stale()
	err = j.call("POST", "/Users/New", map[string]string{"Name": name, "Password": pw}, &u)
	return u, err
}

func (j *JF) delete(id string) error {
	defer j.stale()
	return j.call("DELETE", "/Users/"+url.PathEscape(id), nil, nil)
}

func (j *JF) setDisabled(id string, off bool) error {
	u, err := j.user(id, 0)
	if err != nil {
		return err
	}
	defer j.stale()
	u.Policy["IsDisabled"] = off
	if !off {
		u.Policy["InvalidLoginAttemptCount"] = 0
	}
	return j.call("POST", "/Users/"+url.PathEscape(id)+"/Policy", u.Policy, nil)
}

// setPassword : cur n'est utile que si le compte technique change son propre mot de passe.
func (j *JF) setPassword(id, cur, pw string) error {
	return j.call("POST", "/Users/Password?userId="+url.QueryEscape(id), map[string]any{"CurrentPw": cur, "NewPw": pw, "ResetPassword": false}, nil)
}

// Droits propres à chaque compte, jamais recopiés d'un autre.
var keepPolicy = map[string]bool{"IsAdministrator": true, "IsDisabled": true, "InvalidLoginAttemptCount": true, "AuthenticationProviderId": true, "PasswordResetProviderId": true}

// overlay : les droits copiés remplacent ceux du compte. Un réglage absent de la copie était vide : les listes sont vidées.
func overlay(cur, prof map[string]any, keep map[string]bool) map[string]any {
	out := map[string]any{}
	for k, v := range cur {
		p, ok := prof[k]
		_, list := v.([]any)
		switch {
		case keep[k]:
			out[k] = v
		case ok && (p != nil || !list):
			out[k] = p
		case list:
			out[k] = []any{}
		case k == "MaxParentalRating" || k == "MaxParentalSubRating":
			out[k] = nil
		default:
			out[k] = v
		}
	}
	for k, p := range prof { // Jellyfin n'écrit pas les valeurs vides, comme la langue audio d'un compte neuf
		if _, ok := cur[k]; !ok && p != nil && !keep[k] {
			out[k] = p
		}
	}
	return out
}

func (j *JF) apply(id string, p *Profile, rights, home bool) error {
	u, err := j.user(id, 0)
	if err != nil {
		return err
	}
	defer j.stale()
	if rights {
		if len(p.Policy) == 0 {
			return errors.New("les droits du compte " + p.From + " sont vides")
		}
		if err = j.call("POST", "/Users/"+url.PathEscape(id)+"/Policy", overlay(u.Policy, p.Policy, keepPolicy), nil); err != nil {
			return err
		}
	}
	if home && len(p.Configuration) > 0 { // langues, sous-titres, ordre des bibliothèques
		if err = j.call("POST", "/Users/Configuration?userId="+url.QueryEscape(id), overlay(u.Config, p.Configuration, nil), nil); err != nil {
			return err
		}
	}
	if home && len(p.Display) > 0 {
		return j.call("POST", displayPath(id), p.Display, nil)
	}
	return nil
}

func displayPath(id string) string {
	return "/DisplayPreferences/usersettings?client=emby&userId=" + url.QueryEscape(id)
}

// snapshot lit les droits d'un compte existant.
func (j *JF) snapshot(id string, home bool) (*Profile, error) {
	u, err := j.user(id, 0)
	if err != nil {
		return nil, err
	}
	if u.is("IsAdministrator") {
		return nil, bad("Choisis un compte ordinaire : les droits d'un administrateur ne se copient pas.")
	}
	p := &Profile{ID: id, Name: "Profil par défaut", Default: true, From: u.Name, Policy: maps.Clone(u.Policy), Configuration: maps.Clone(u.Config)}
	if home {
		if err = j.call("GET", displayPath(id), nil, &p.Display); err != nil {
			return nil, err
		}
	}
	fs, _ := j.folders()
	p.Libraries = libraries(u.Policy, fs)
	return p, nil
}

type folder struct{ ID, Name string }

// folders donne les bibliothèques de Jellyfin.
func (j *JF) folders() ([]folder, error) {
	j.mu.Lock()
	if time.Since(j.foldAt) < 30*time.Second {
		defer j.mu.Unlock()
		return j.fold, nil
	}
	j.mu.Unlock()
	// Pas /Library/MediaFolders : Jellyfin y cite encore les bibliothèques retirées.
	var a []struct{ ItemId, Name, CollectionType string }
	if err := j.call("GET", "/Library/VirtualFolders", nil, &a); err != nil {
		return nil, err
	}
	l := []folder{}
	for _, f := range a {
		if f.ItemId != "" && f.CollectionType != "playlists" { // dossier interne de Jellyfin, pas une bibliothèque
			l = append(l, folder{f.ItemId, f.Name})
		}
	}
	slices.SortFunc(l, func(a, b folder) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	j.mu.Lock()
	j.fold, j.foldAt = l, time.Now()
	j.mu.Unlock()
	return l, nil
}

// rights résume des droits pour l'administrateur. fs : les bibliothèques, nil si elles sont inconnues.
type rights struct {
	Libraries             string
	All, Download, Delete bool
	Folders               []string // bibliothèques permises, si All est faux
}

func rightsOf(pol map[string]any, fs []folder) rights {
	b := func(k string) bool { x, _ := pol[k].(bool); return x }
	some, _ := pol["EnableContentDeletionFromFolders"].([]any)
	on := []string{}
	l, _ := pol["EnabledFolders"].([]any)
	for _, f := range fs {
		if slices.Contains(l, any(f.ID)) {
			on = append(on, f.ID)
		}
	}
	return rights{libraries(pol, fs), b("EnableAllFolders"), b("EnableContentDownloading"), b("EnableContentDeletion") || len(some) > 0, on}
}

func libraries(pol map[string]any, fs []folder) string {
	if all, _ := pol["EnableAllFolders"].(bool); all {
		return "toutes"
	}
	ids := map[string]bool{}
	l, _ := pol["EnabledFolders"].([]any)
	for _, x := range l {
		ids[fmt.Sprint(x)] = true
	}
	if len(ids) == 0 {
		return "aucune"
	}
	if fs == nil {
		return plural(len(ids), "bibliothèque")
	}
	names := []string{}
	for _, f := range fs {
		if ids[f.ID] {
			names = append(names, f.Name)
		}
	}
	if len(names) == 0 {
		return "aucune"
	}
	return strings.Join(names, ", ")
}

// setRights change seulement les droits demandés ; tous les autres restent comme dans Jellyfin.
func (j *JF) setRights(id, libs string, folders []string, download *bool) error {
	pol := map[string]any{}
	switch libs {
	case "":
	case "all":
		pol["EnableAllFolders"], pol["EnabledFolders"] = true, []any{}
	case "some":
		fs, err := j.folders()
		if err != nil {
			return err
		}
		on := []any{}
		for _, f := range fs {
			if slices.Contains(folders, f.ID) {
				on = append(on, f.ID)
			}
		}
		if len(on) == 0 {
			return bad("Choisis au moins une bibliothèque.")
		}
		pol["EnableAllFolders"], pol["EnabledFolders"] = false, on
	default:
		return bad("Choix de bibliothèques inconnu.")
	}
	if download != nil {
		pol["EnableContentDownloading"] = *download
	}
	if len(pol) == 0 {
		return nil
	}
	u, err := j.user(id, 0)
	if err != nil {
		return err
	}
	defer j.stale()
	p := maps.Clone(u.Policy)
	maps.Copy(p, pol)
	return j.call("POST", "/Users/"+url.PathEscape(id)+"/Policy", p, nil)
}

// refReq choisit le compte modèle : un compte existant (User), ou un nouveau.
// readOnly : ce que le compte créé ne peut pas faire. Il regarde, sans télécharger, supprimer ni modifier.
var readOnly = []string{"EnableContentDownloading", "EnableContentDeletion", "EnableCollectionManagement", "EnableSubtitleManagement", "EnableLyricManagement", "EnableLiveTvManagement", "EnableMediaConversion", "EnablePublicSharing", "EnableRemoteControlOfOtherUsers", "EnableSharedDeviceControl"}

type refReq struct {
	User, Name string
	Folders    []string
	Like       string // administrateur dont l'interface est reprise ; vide : le compte technique
}

// reference rend les droits du compte choisi. Un compte créé ici est désactivé : personne ne s'y connecte, il porte seulement les droits.
func (j *JF) reference(q refReq) (*Profile, error) {
	if q.User != "" {
		return j.snapshot(q.User, true)
	}
	q.Name = strings.TrimSpace(q.Name)
	if !nameRe.MatchString(q.Name) {
		return nil, bad("Donne un nom valide au compte modèle.")
	}
	l, err := j.users(0)
	if err != nil {
		return nil, err
	}
	var like *JUser
	for i, u := range l {
		if u.is("IsAdministrator") && u.ID == or(q.Like, j.technical()) {
			like = &l[i]
		}
		if strings.EqualFold(u.Name, q.Name) {
			return nil, bad("Un compte « " + u.Name + " » existe déjà : choisis-le comme compte existant, ou change de nom.")
		}
	}
	if like == nil {
		return nil, bad("Choisis l'administrateur dont l'interface est reprise.")
	}
	face := &Profile{From: like.Name, Configuration: like.Config}
	if err = j.call("GET", displayPath(like.ID), nil, &face.Display); err != nil {
		return nil, err
	}
	fs, err := j.folders()
	if err != nil {
		return nil, err
	}
	on := []any{}
	for _, f := range fs {
		if slices.Contains(q.Folders, f.ID) {
			on = append(on, f.ID)
		}
	}
	if len(on) == 0 && len(fs) > 0 {
		return nil, bad("Choisis au moins une bibliothèque.")
	}
	u, err := j.create(q.Name, token()+token())
	if err != nil {
		return nil, err
	}
	pol := map[string]any{"IsDisabled": true, "IsAdministrator": false, "EnableAllFolders": len(on) == len(fs), "EnabledFolders": on, "EnableContentDeletionFromFolders": []any{}}
	for _, k := range readOnly {
		pol[k] = false
	}
	var p *Profile
	if err = j.apply(u.ID, face, false, true); err == nil {
		p, err = j.restrict(u.ID, pol)
	}
	if err != nil {
		if e := j.delete(u.ID); e != nil {
			logf("compte %s incomplet et non retiré : %v", q.Name, e)
		}
	}
	return p, err
}

func (j *JF) restrict(id string, pol map[string]any) (*Profile, error) {
	u, err := j.user(id, 0)
	if err != nil {
		return nil, err
	}
	maps.Copy(u.Policy, pol)
	if err = j.call("POST", "/Users/"+url.PathEscape(id)+"/Policy", u.Policy, nil); err != nil {
		return nil, err
	}
	j.stale()
	return j.snapshot(id, true)
}
