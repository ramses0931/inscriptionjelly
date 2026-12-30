package main

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Données de l'application : un seul fichier JSON, écrit de façon atomique.

type User struct {
	Name     string     `json:"name"` // dernier nom connu, pour l'historique
	Mail     string     `json:"mail"`
	Label    string     `json:"label"`
	Contact  bool       `json:"contact"`
	Admin    bool       `json:"admin"`
	Expiry   *time.Time `json:"expiry,omitempty"`
	Span     [4]int     `json:"span"`            // délai automatique, compté depuis la dernière activité ; à 0 : date fixe
	Since    *time.Time `json:"since,omitempty"` // création, réactivation ou remise à zéro : départ du délai tant qu'il n'y a pas d'activité plus récente
	Reminded bool       `json:"reminded,omitempty"`
	Expired  bool       `json:"expired,omitempty"` // échéance passée, déjà traitée
	Cut      bool       `json:"cut,omitempty"`     // désactivé par le programme, pas par un administrateur : peut être réactivé si le délai change
}

type Link struct {
	Code string `json:"code"`
	Mail string `json:"mail,omitempty"` // destinataire : adresse imposée à l'inscription
}

type Use struct {
	Name string    `json:"name"`
	At   time.Time `json:"at"`
}

type Invite struct {
	ID           string    `json:"id"`
	Label        string    `json:"label"`
	Created      time.Time `json:"created"`
	Until        time.Time `json:"until"`
	Max          int       `json:"max"` // 0 : illimité
	UsedBy       []Use     `json:"usedBy"`
	Used         int       `json:"used"`
	Profile      string    `json:"profile,omitempty"` // ancien nom de profil, converti à la lecture
	Copy         *Profile  `json:"copy,omitempty"`    // autre compte dont les droits sont donnés ; vide : le compte modèle
	UserLabel    string    `json:"userLabel"`
	Account      [4]int    `json:"account"` // durée du compte : mois, jours, heures, minutes
	Links        []Link    `json:"links"`
	NotifyExpiry bool      `json:"notifyExpiry"`
	NotifyCreate bool      `json:"notifyCreate"`
}

// Profile garde les droits d'un compte Jellyfin. Ils sont relus dans Jellyfin à chaque inscription ;
// cette copie ne sert que si le compte a disparu ou est devenu administrateur.
type Profile struct {
	ID            string         `json:"id,omitempty"`
	Name          string         `json:"name"`
	Default       bool           `json:"default"`
	Libraries     string         `json:"libraries"`
	From          string         `json:"from"`
	Policy        map[string]any `json:"policy"`
	Configuration map[string]any `json:"configuration"`
	Display       map[string]any `json:"display,omitempty"`
}

type Template struct {
	Name    string `json:"name"`
	Subject string `json:"subject"`
	Lead    string `json:"lead,omitempty"`
	HTML    string `json:"html"`
}

type Activity struct {
	ID   string    `json:"id"`
	Kind string    `json:"kind"`
	Text string    `json:"text"`
	By   string    `json:"by"`
	Time time.Time `json:"time"`
}

type Reset struct {
	Hash  string    `json:"hash"`
	User  string    `json:"user"`
	Until time.Time `json:"until"`
}

type State struct {
	Version   int               `json:"version"`
	Users     map[string]*User  `json:"users"`
	Invites   []*Invite         `json:"invites"`
	Profiles  []*Profile        `json:"profiles"` // un seul : le compte modèle des nouveaux comptes
	Templates []*Template       `json:"templates"`
	Messages  map[string]string `json:"messages"`
	Activity  []Activity        `json:"activity"`
	Resets    []Reset           `json:"resets"`
	Settings  Settings          `json:"settings"`
	Secrets   map[string]string `json:"secrets"` // chiffrés
	Logo      string            `json:"logo,omitempty"`
	Report    []string          `json:"report"`
	Mailings  []*Mailing        `json:"mailings,omitempty"`
	MailUID   uint32            `json:"noticeUID,omitempty"` // dernier avis de remise lu
	MailValid uint32            `json:"mailValid,omitempty"`
}

type Store struct {
	mu  sync.Mutex
	dir string
	key []byte
	s   *State
}

const maxActivity = 5000

func token() string { b := make([]byte, 16); rand.Read(b); return hex.EncodeToString(b) }

func openStore(dir string) (*Store, error) {
	st := &Store{dir: dir}
	if err := os.MkdirAll(filepath.Join(dir, "sauvegardes"), 0o700); err != nil {
		return nil, fmt.Errorf("le dossier de données n'est pas accessible en écriture : %w", err)
	}
	kf := filepath.Join(dir, "cle.bin")
	k, err := os.ReadFile(kf)
	if errors.Is(err, os.ErrNotExist) {
		if _, e := os.Stat(filepath.Join(dir, "etat.json")); e == nil {
			return nil, errors.New("cle.bin a disparu alors que etat.json existe : remets ce fichier en place")
		}
		k = make([]byte, 32)
		rand.Read(k)
		err = writeAtomic(kf, k)
	}
	if err != nil {
		return nil, err
	}
	if len(k) != 32 {
		return nil, errors.New("cle.bin est abîmé")
	}
	st.key = k
	b, err := os.ReadFile(filepath.Join(dir, "etat.json"))
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	st.s, err = decodeState(b)
	return st, err
}

func decodeState(b []byte) (*State, error) {
	s := &State{Settings: Settings{NewYears: 1}} // valeur gardée par un fichier plus ancien que ce réglage
	if err := json.Unmarshal(b, s); err != nil {
		return nil, fmt.Errorf("fichier de données illisible : %w", err)
	}
	if s.Version != 1 || s.Users == nil {
		return nil, errors.New("ce fichier n'est pas une sauvegarde de cette application")
	}
	if s.Messages == nil {
		s.Messages = map[string]string{}
	}
	if s.Secrets == nil {
		s.Secrets = map[string]string{}
	}
	s.normalize()
	return s, nil
}

func writeAtomic(name string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(name), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}

func (st *Store) save() error {
	b, err := json.Marshal(st.s)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(st.dir, "etat.json"), b)
}

// view donne accès aux données en lecture ; edit enregistre ensuite, et annule tout si fn ou l'écriture échoue.
func (st *Store) view(fn func(s *State)) { st.mu.Lock(); defer st.mu.Unlock(); fn(st.s) }

func (st *Store) edit(fn func(s *State) error) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	old, err := json.Marshal(st.s)
	if err != nil {
		return err
	}
	if err = fn(st.s); err == nil {
		if len(st.s.Activity) > maxActivity {
			st.s.Activity = st.s.Activity[:maxActivity]
		}
		err = st.save()
	}
	if err != nil {
		if back, e := decodeState(old); e == nil {
			st.s = back
		}
	}
	return err
}

func (st *Store) init(s *State) error { st.mu.Lock(); defer st.mu.Unlock(); st.s = s; return st.save() }

func (s *State) log(kind, text, by string) {
	s.Activity = append([]Activity{{ID: token(), Kind: kind, Text: text, By: by, Time: time.Now()}}, s.Activity...)
}

func (s *State) user(id string) *User {
	if s.Users[id] == nil {
		s.Users[id] = &User{Contact: true}
	}
	return s.Users[id]
}

// ref donne le compte modèle, ou nil s'il n'est pas encore choisi.
func (s *State) ref() *Profile {
	for _, p := range s.Profiles {
		if p.Default {
			return p
		}
	}
	if len(s.Profiles) > 0 {
		return s.Profiles[0]
	}
	return nil
}

// normalize convertit les anciens profils : celui par défaut devient la référence, les autres restent dans leurs invitations.
func (s *State) normalize() {
	r := s.ref()
	for _, i := range s.Invites {
		for _, p := range s.Profiles {
			if p.Name == i.Profile && p != r && i.Copy == nil {
				i.Copy = p
			}
		}
		i.Profile = ""
	}
	if r != nil {
		r.Default = true
		s.Profiles = []*Profile{r}
	}
}

// owns dit si ces droits sont ceux de ce compte.
func (p *Profile) owns(u JUser) bool {
	if p.ID != "" {
		return p.ID == u.ID
	}
	return p.From != "" && strings.EqualFold(p.From, u.Name)
}

// account retrouve le compte dans Jellyfin. nil : disparu, ou devenu administrateur.
func (p *Profile) account(l []JUser) *JUser {
	for i := range l {
		if p.owns(l[i]) && !l[i].is("IsAdministrator") {
			return &l[i]
		}
	}
	return nil
}

// end donne l'expiration du compte : le délai automatique repart de la dernière activité, sans jamais avancer la date.
func (x *User) end(u JUser) *time.Time {
	if t := u.seen(); x.Expiry != nil && x.Span != [4]int{} && t != nil {
		if e := addSpan(*t, x.Span); e.After(*x.Expiry) {
			return &e
		}
	}
	return x.Expiry
}

// never dit si ce compte n'expire jamais : un administrateur, ou le compte modèle.
func (s *State) never(u JUser) bool {
	x := s.Users[u.ID]
	r := s.ref()
	return u.is("IsAdministrator") || x != nil && x.Admin || r != nil && r.owns(u)
}

// --- secrets

func (st *Store) seal(v string) string {
	if v == "" {
		return ""
	}
	g := st.gcm()
	n := make([]byte, g.NonceSize())
	rand.Read(n)
	return base64.StdEncoding.EncodeToString(g.Seal(n, n, []byte(v), nil))
}

func (st *Store) unseal(v string) (string, error) {
	if v == "" {
		return "", nil
	}
	b, err := base64.StdEncoding.DecodeString(v)
	g := st.gcm()
	if err != nil || len(b) < g.NonceSize() {
		return "", errors.New("secret illisible")
	}
	p, err := g.Open(nil, b[:g.NonceSize()], b[g.NonceSize():], nil)
	if err != nil {
		return "", errors.New("secret illisible : la clé a changé")
	}
	return string(p), nil
}

func (st *Store) gcm() cipher.AEAD {
	b, err := aes.NewCipher(st.key)
	if err != nil {
		panic(err)
	}
	g, err := cipher.NewGCM(b)
	if err != nil {
		panic(err)
	}
	return g
}

func (st *Store) secret(name string) (v string) {
	var err error
	st.view(func(s *State) { v, err = st.unseal(s.Secrets[name]) })
	if err != nil {
		logf("secret %s : %v", name, err)
	}
	return v
}

// --- sauvegardes : contenu entièrement chiffré avec la clé de l'application

var backupName = regexp.MustCompile(`^inscriptions-\d{8}-\d{6}(-[a-z]+)?\.sauvegarde$`)

func (st *Store) backup(tag string) (string, error) {
	st.mu.Lock()
	b, err := json.Marshal(st.s)
	st.mu.Unlock()
	if err != nil {
		return "", err
	}
	var z bytes.Buffer
	w := gzip.NewWriter(&z)
	w.Write(b)
	w.Close()
	name := "inscriptions-" + time.Now().Format("20060102-150405") + tag + ".sauvegarde"
	if err = writeAtomic(filepath.Join(st.dir, "sauvegardes", name), []byte(st.seal(z.String()))); err != nil {
		return "", err
	}
	all := st.backups()
	for i, n := range all {
		if i >= 20 {
			os.Remove(filepath.Join(st.dir, "sauvegardes", n))
		}
	}
	return name, nil
}

func (st *Store) backups() []string {
	out := []string{}
	l, _ := os.ReadDir(filepath.Join(st.dir, "sauvegardes"))
	for _, f := range l {
		if backupName.MatchString(f.Name()) {
			out = append(out, f.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(out)))
	return out
}

func (st *Store) restore(name string) error {
	if !backupName.MatchString(name) {
		return errors.New("sauvegarde inconnue")
	}
	b, err := os.ReadFile(filepath.Join(st.dir, "sauvegardes", name))
	if err != nil {
		return errors.New("sauvegarde introuvable")
	}
	p, err := st.unseal(string(b))
	if err != nil {
		return err
	}
	z, err := gzip.NewReader(strings.NewReader(p))
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(z)
	if err != nil {
		return err
	}
	s, err := decodeState(raw)
	if err != nil {
		return err
	}
	if st.s != nil { // rien à garder lors d'une première installation
		if _, err = st.backup("-avant"); err != nil {
			return err
		}
	}
	s.stop("")     // une annonce en file ce jour-là ne doit pas repartir
	s.Resets = nil // un lien de réinitialisation déjà utilisé ne doit pas redevenir valable
	return st.init(s)
}
