package main

import (
	"net/http"
	"strings"
)

// Notes de version : fichier public du dépôt, lu seulement quand un administrateur les ouvre.
const notesURL = "https://raw.githubusercontent.com/ramses0931/inscriptionjelly/main/NOUVEAUTES.md"

type newsItem struct {
	Title string `json:"title"` // partie en gras ; peut être vide
	Text  string `json:"text"`
}

type newsGroup struct {
	Name  string     `json:"name"` // Nouveau, Amélioré, Corrigé
	Items []newsItem `json:"items"`
}

// newsOf ne garde que la note d'une version, avec sa date. Le résultat est du texte simple : la page l'affiche sans l'interpréter.
func newsOf(md, v string) (l []newsGroup, date string) {
	in := false
	for _, s := range strings.Split(md, "\n") {
		s = strings.TrimSpace(s)
		if h, ok := strings.CutPrefix(s, "## "); ok {
			name, rest, _ := strings.Cut(h, " ")
			if in = name == v; in {
				date = strings.Trim(rest, "()")
			}
			continue
		}
		if !in || s == "" {
			continue
		}
		if g, ok := strings.CutPrefix(s, "**"); ok && strings.HasSuffix(g, "**") {
			l = append(l, newsGroup{Name: strings.TrimSuffix(g, "**")})
			continue
		}
		if len(l) == 0 {
			l = append(l, newsGroup{})
		}
		x := newsItem{Text: strings.TrimPrefix(s, "- ")}
		if b, ok := strings.CutPrefix(x.Text, "**"); ok {
			if t, rest, ok := strings.Cut(b, "**"); ok {
				x = newsItem{t, rest}
			}
		}
		x.Text = strings.NewReplacer("**", "", "`", "").Replace(x.Text)
		g := &l[len(l)-1]
		g.Items = append(g.Items, x)
	}
	return l, date
}

// adminNews rend les nouveautés de la version à télécharger, et d'elle seule.
func (a *App) adminNews(m me, w http.ResponseWriter, r *http.Request) (any, error) {
	v, _ := a.update.Load().(string)
	if v == "" {
		return nil, bad("Tu as déjà la dernière version.")
	}
	b, err := download(r.Context(), a.notes)
	if err != nil {
		logf("lecture des nouveautés impossible : %v", err)
		return nil, bad("Les nouveautés n'ont pas pu être lues. Réessaie plus tard : la mise à jour reste possible.")
	}
	l, date := newsOf(string(b), v)
	if len(l) == 0 {
		return nil, bad("La liste des nouveautés de cette version n'est pas encore en ligne. Réessaie dans quelques minutes.")
	}
	return map[string]any{"version": v, "date": date, "groups": l}, nil
}
