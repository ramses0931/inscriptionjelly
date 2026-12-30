package main

import (
	"encoding/json"
	"errors"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
)

type Settings struct {
	ServerName     string `json:"serverName"`
	PublicURL      string `json:"publicURL"` // adresse de cette application, pour les liens des mails
	HelpText       string `json:"helpText"`
	SuccessText    string `json:"successText"`
	SessionMinutes int    `json:"sessionMinutes"`

	JellyfinURL    string `json:"jellyfinURL"`
	JellyfinPublic string `json:"jellyfinPublic"`
	JellyfinUser   string `json:"jellyfinUser"`

	SMTPHost string `json:"smtpHost"`
	SMTPPort int    `json:"smtpPort"`
	SMTPEnc  string `json:"smtpEnc"` // ssl ou starttls
	SMTPUser string `json:"smtpUser"`
	IMAPHost string `json:"imapHost"` // boîte où reviennent les avis de remise ; vide : même serveur que l'envoi
	Hello    string `json:"hello"`
	FromMail string `json:"fromMail"`
	FromName string `json:"fromName"`
	Footer   string `json:"footer"`

	PwMin     int `json:"pwMin"`
	PwUpper   int `json:"pwUpper"`
	PwLower   int `json:"pwLower"`
	PwNumber  int `json:"pwNumber"`
	PwSpecial int `json:"pwSpecial"`

	Welcome      bool              `json:"welcome"`
	ExpiryMail   bool              `json:"expiryMail"`
	ReminderDays int               `json:"reminderDays"` // 0 : pas de rappel
	Subjects     map[string]string `json:"subjects"`

	// expiration donnée à chaque nouveau compte ; tout à 0 : aucune
	NewYears  int `json:"newYears"`
	NewMonths int `json:"newMonths"`
	NewDays   int `json:"newDays"`
}

// Messages : clé, sujet et texte d'origine. Les clés sont celles de jfa-go.
type msgDef struct{ key, subject, html string }

var msgDefs = []msgDef{
	{"ExpiryReminder", "Ton compte expire bientôt", "<p>Bonjour {username},</p><p>Ton compte expire le {date} à {time}, dans {expiresIn}.</p>"},
	{"InviteEmail", "Invitation", "<p>Bonjour,</p><p>Tu es invité à créer un compte. Suis ce lien avant le {date} à {time} :</p><p>{inviteURL}</p>"},
	{"InviteExpiry", "Une invitation a expiré", "<p>L'invitation {code} a expiré le {time}.</p>"},
	{"PasswordReset", "Réinitialisation du mot de passe", "<p>Bonjour {username},</p><p>Une réinitialisation de ton mot de passe a été demandée. Suis ce lien dans les {expiresInMinutes} :</p><p>{pin}</p><p>Si tu n'as rien demandé, ignore ce mail.</p>"},
	{"UserCreated", "Un compte a été créé", "<p>Le compte {name} ({address}) a été créé le {time} avec l'invitation {code}.</p>"},
	{"UserDeleted", "Ton compte a été supprimé", "<p>Bonjour {username},</p><p>Ton compte a été supprimé.</p><p>{reason}</p>"},
	{"UserDisabled", "Ton compte a été désactivé", "<p>Bonjour {username},</p><p>Ton compte a été désactivé.</p><p>{reason}</p>"},
	{"UserEnabled", "Ton compte a été réactivé", "<p>Bonjour {username},</p><p>Ton compte a été réactivé.</p><p>{reason}</p>"},
	{"UserExpired", "Ton compte a expiré", "<p>Bonjour {username},</p><p>Ton compte a expiré. Contacte l'administrateur pour le prolonger.</p>"},
	{"UserExpiryAdjusted", "L'expiration de ton compte a changé", "<p>Bonjour {username},</p><p>Ton compte expire maintenant le {newExpiry}.</p><p>{reason}</p>"},
	{"WelcomeEmail", "Bienvenue", "<p>Bonjour {username},</p><p>Ton compte est prêt. Connecte-toi ici :</p><p>{jellyfinURL}</p>"},
	{"UserLogin", "", ""},
	{"UserPage", "", ""},
	{"PostSignupCard", "", ""},
	{"PreSignupCard", "", ""},
}

func msgOf(key string) *msgDef {
	for i := range msgDefs {
		if msgDefs[i].key == key {
			return &msgDefs[i]
		}
	}
	return nil
}

var months = [...]string{"Janvier", "Février", "Mars", "Avril", "Mai", "Juin", "Juillet", "Août", "Septembre", "Octobre", "Novembre", "Décembre"}

// monthNames donne le nom du mois en cours et celui du mois précédent.
func monthNames(t time.Time) (now, last string) {
	m := int(t.Month()) - 1
	return months[m], months[(m+11)%12]
}

// vars ajoute aux variables d'un message celles qui sont disponibles partout.
func (c Settings) vars(own map[string]string) map[string]string {
	v := map[string]string{"adminMail": c.FromMail, "serverName": c.ServerName, "siteURL": c.PublicURL, "jellyfinURL": c.JellyfinPublic, "myAccountURL": c.PublicURL + "/mon-compte", "today": time.Now().Format("02/01/2006")}
	v["month"], v["lastMonth"] = monthNames(time.Now())
	for k, x := range own {
		v[k] = x
	}
	return v
}

func (s *State) message(key string) (subject, body string) {
	d := msgOf(key)
	subject, body = d.subject, d.html
	if v := s.Settings.Subjects[key]; v != "" {
		subject = v
	}
	if v := s.Messages[key]; v != "" {
		body = v
	}
	return subject, body
}

var mailRe = regexp.MustCompile(`^[^\s@<>,;"\\]+@[^\s@<>,;"\\]+\.[^\s@<>,;"\\]+$`)

func validMail(a string) bool {
	_, err := mail.ParseAddress(a)
	return err == nil && len(a) <= 254 && mailRe.MatchString(a)
}

func webURL(u string) bool {
	p, err := url.Parse(u)
	return err == nil && (p.Scheme == "http" || p.Scheme == "https") && p.Host != "" && p.User == nil && p.RawQuery == "" && p.Fragment == ""
}

func (c Settings) newSpan() [4]int { return [4]int{c.NewYears*12 + c.NewMonths, c.NewDays} }

// newExpiry donne la fin d'un compte créé maintenant : la durée propre à l'invitation, sinon le délai des réglages.
func (c Settings) newExpiry(now time.Time, own [4]int) *time.Time {
	if own == [4]int{} {
		own = c.newSpan()
	}
	if own == [4]int{} {
		return nil
	}
	t := addSpan(now, own)
	return &t
}

// merge applique les champs reçus et contrôle le résultat.
func (c Settings) merge(raw json.RawMessage) (Settings, error) {
	n := c
	n.Subjects = map[string]string{}
	for k, v := range c.Subjects {
		n.Subjects[k] = v
	}
	if err := json.Unmarshal(raw, &n); err != nil {
		return c, errors.New("un réglage n'a pas le bon format")
	}
	for k, v := range n.Subjects {
		if d := msgOf(k); d == nil || strings.ContainsAny(v, "\r\n") || len(v) > 200 {
			return c, errors.New("un sujet de mail n'est pas valide")
		}
	}
	n.PublicURL, n.JellyfinURL, n.JellyfinPublic = strings.TrimRight(n.PublicURL, "/"), strings.TrimRight(n.JellyfinURL, "/"), strings.TrimRight(n.JellyfinPublic, "/")
	for _, t := range []*string{&n.ServerName, &n.JellyfinUser, &n.SMTPHost, &n.SMTPUser, &n.IMAPHost, &n.Hello, &n.FromMail, &n.FromName} {
		*t = strings.TrimSpace(*t)
		if strings.ContainsAny(*t, "\r\n") {
			return c, errors.New("un réglage contient un retour à la ligne")
		}
	}
	bad := func(ok bool, m string) error {
		if ok {
			return nil
		}
		return errors.New(m)
	}
	return n, errors.Join(
		bad(n.ServerName != "", "Le nom du serveur est vide."),
		bad(webURL(n.PublicURL), "L'adresse de l'application n'est pas valide."),
		bad(webURL(n.JellyfinURL) && webURL(n.JellyfinPublic), "Une adresse de Jellyfin n'est pas valide."),
		bad(n.JellyfinUser != "", "L'identifiant du compte technique est vide."),
		bad(n.FromMail == "" && n.SMTPHost == "" || validMail(n.FromMail), "L'adresse d'expédition n'est pas valide."),
		bad((n.SMTPHost != "" || n.FromMail == "") && n.SMTPPort > 0 && n.SMTPPort < 65536, "Le serveur d'envoi ou son port n'est pas valide."),
		bad(n.IMAPHost == "" || regexp.MustCompile(`^[A-Za-z0-9.-]+$`).MatchString(n.IMAPHost), "Le serveur de réception n'est pas valide."),
		bad(n.SMTPEnc == "ssl" || n.SMTPEnc == "starttls", "Le chiffrement des mails doit être SSL/TLS ou STARTTLS."),
		bad(n.Hello == "" || regexp.MustCompile(`^[A-Za-z0-9.-]+$`).MatchString(n.Hello), "Le nom présenté au serveur d'envoi n'est pas valide."),
		bad(n.SessionMinutes >= 5 && n.SessionMinutes <= 480, "La déconnexion doit être entre 5 et 480 minutes."),
		bad(n.PwMin >= 8 && n.PwMin <= 64, "Le mot de passe doit faire au moins 8 caractères."),
		bad(n.PwUpper >= 0 && n.PwLower >= 0 && n.PwNumber >= 0 && n.PwSpecial >= 0 && n.PwUpper+n.PwLower+n.PwNumber+n.PwSpecial <= 32, "Les règles de mot de passe ne sont pas valides."),
		bad(n.ReminderDays >= 0 && n.ReminderDays <= 60, "Le rappel doit être entre 0 et 60 jours."),
		bad(n.NewYears >= 0 && n.NewYears <= 50 && n.NewMonths >= 0 && n.NewMonths <= 600 && n.NewDays >= 0 && n.NewDays <= 10000, "Le délai d'expiration des nouveaux comptes n'est pas valide."),
	)
}

func (c Settings) checkPassword(pw string) error {
	var n, up, lo, di, sp int
	for _, r := range pw {
		n++
		switch {
		case unicode.IsUpper(r):
			up++
		case unicode.IsLower(r):
			lo++
		case unicode.IsDigit(r):
			di++
		case !unicode.IsLetter(r) && !unicode.IsSpace(r):
			sp++
		}
	}
	if n < max(8, c.PwMin) || n > 200 || up < c.PwUpper || lo < c.PwLower || di < c.PwNumber || sp < c.PwSpecial {
		return errors.New("Le mot de passe ne respecte pas les règles demandées.")
	}
	return nil
}

var nameRe = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} \-'._@+]{0,48}[\p{L}\p{N}\-'._@+]$|^[\p{L}\p{N}]$`)

func (c Settings) hello() string {
	if strings.Contains(c.Hello, ".") {
		return c.Hello
	}
	_, d, _ := strings.Cut(c.FromMail, "@") // un nom sans point est refusé ou mal noté par certains serveurs
	return d
}
