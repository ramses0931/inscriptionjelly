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

// latest rend la version publiée la plus récente, ou "" si celle-ci est à jour.
func latest(ctx context.Context, url string) (string, error) {
	c, end := context.WithTimeout(ctx, 20*time.Second)
	defer end()
	r, err := http.NewRequestWithContext(c, "GET", url, nil)
	if err != nil {
		return "", err
	}
	r.Header.Set("User-Agent", "inscriptionjelly")
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", errors.New("réponse " + res.Status)
	}
	var q struct{ Results []struct{ Name string } }
	if err = json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&q); err != nil {
		return "", err
	}
	best := version
	for _, t := range q.Results {
		if newer(t.Name, best) {
			best = t.Name
		}
	}
	if best == version {
		return "", nil
	}
	return best, nil
}

// updates cherche une nouvelle version au démarrage puis deux fois par jour. Sans Internet, le logiciel marche normalement.
func (a *App) updates(ctx context.Context, url string) {
	for {
		v, err := latest(ctx, url)
		if err != nil {
			logf("recherche de mise à jour impossible : %v", err)
		} else {
			if old, _ := a.update.Swap(v).(string); v != "" && v != old {
				logf("nouvelle version disponible : %s", v)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(12 * time.Hour):
		}
	}
}
