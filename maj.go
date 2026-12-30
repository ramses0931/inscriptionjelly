package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Versions publiées : liste publique de Docker Hub, lue sans compte. Rien sur l'installation n'est envoyé.
const tagsURL = "https://hub.docker.com/v2/repositories/ramses0931/inscriptionjelly/tags?page_size=50&ordering=last_updated"

var release = regexp.MustCompile(`^\d{1,4}\.\d{1,4}\.\d{1,4}$`)

// newer dit si la version a est plus récente que b, nombre par nombre : 1.10.0 vient après 1.9.0.
func newer(a, b string) bool {
	if !release.MatchString(a) || !release.MatchString(b) {
		return false
	}
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range x {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return m > n
		}
	}
	return false
}

// download lit une page publique, sans rien envoyer sur l'installation.
func download(ctx context.Context, url string) ([]byte, error) {
	c, end := context.WithTimeout(ctx, 20*time.Second)
	defer end()
	r, err := http.NewRequestWithContext(c, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	r.Header.Set("User-Agent", "inscriptionjelly")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, errors.New("réponse " + res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 2<<20))
}

// latest rend la version que « latest » désigne sur Docker Hub si elle est plus récente, sinon "".
// Une version dont l'étiquette « latest » n'a pas encore suivi n'est pas annoncée : le NAS téléchargerait l'ancienne.
func latest(ctx context.Context, url string) (string, error) {
	b, err := download(ctx, url)
	if err != nil {
		return "", err
	}
	var q struct {
		Results []struct{ Name, Digest string }
	}
	if err = json.Unmarshal(b, &q); err != nil {
		return "", err
	}
	ready := ""
	for _, t := range q.Results {
		if t.Name == "latest" {
			ready = t.Digest
		}
	}
	best := version
	for _, t := range q.Results {
		if ready != "" && t.Digest == ready && newer(t.Name, best) {
			best = t.Name
		}
	}
	if best == version {
		return "", nil
	}
	return best, nil
}

// adminCheckUpdate cherche tout de suite, à la demande. En cas d'échec, ce qui était connu est gardé.
func (a *App) adminCheckUpdate(m me, w http.ResponseWriter, r *http.Request) (any, error) {
	v, err := latest(r.Context(), a.tags)
	if err != nil {
		logf("recherche de mise à jour impossible : %v", err)
		return nil, bad("La recherche n'a pas abouti : Docker Hub ne répond pas. Vérifie la connexion à Internet et réessaie plus tard.")
	}
	a.update.Store(v)
	return map[string]string{"update": v}, nil
}

// Rythme choisi : un contrôle au démarrage, un autre 12 heures après, puis toutes les 5 heures.
const firstCheck, nextChecks = 12 * time.Hour, 5 * time.Hour

// updates cherche une nouvelle version au démarrage puis à ce rythme. Sans Internet, le logiciel marche normalement.
func (a *App) updates(ctx context.Context) {
	down, wait := false, firstCheck
	for {
		v, err := latest(ctx, a.tags)
		if err != nil {
			if !down && ctx.Err() == nil { // une seule ligne par panne dans le journal
				logf("recherche de mise à jour impossible : %v", err)
			}
			down = true
		} else {
			down = false
			if old, _ := a.update.Swap(v).(string); v != "" && v != old {
				logf("nouvelle version disponible : %s", v)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = nextChecks
	}
}
