package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
)

// Logo : State.Logo vaut "" ou "-" pour aucun, sinon un PNG en base64. Le programme n'en contient pas.
const noLogo = "-"

func (s *State) logo() []byte {
	switch s.Logo {
	case "", noLogo:
		return nil
	}
	b, _ := base64.StdEncoding.DecodeString(s.Logo)
	return b
}

// takeLogo enregistre au démarrage le fichier logo.png du dossier de données, si aucun choix de logo n'a encore été fait.
func (s *Store) takeLogo() {
	none := false
	s.view(func(x *State) { none = x.Logo == "" })
	b, err := os.ReadFile(filepath.Join(s.dir, "logo.png"))
	if !none || err != nil {
		return
	}
	t, err := cleanLogo(base64.StdEncoding.EncodeToString(b))
	if err == nil {
		err = s.edit(func(x *State) error { x.Logo = t; return nil })
	}
	if err != nil {
		logf("logo.png n'est pas utilisable : %v", err)
		return
	}
	logf("logo.png enregistré comme logo")
}

func logoTag(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:6])
}

// cleanLogo contrôle l'image reçue et la réécrit : seuls les points de l'image sont gardés.
func cleanLogo(t string) (string, error) {
	if t == noLogo {
		return t, nil
	}
	wrong := bad("Ce logo n'est pas utilisable. Choisis une image PNG, JPEG, WebP, GIF ou SVG.")
	b, err := base64.StdEncoding.DecodeString(t)
	if err != nil || len(b) > 600<<10 {
		return "", wrong
	}
	if c, err := png.DecodeConfig(bytes.NewReader(b)); err != nil || c.Width < 1 || c.Height < 1 || c.Width > 1000 || c.Height > 1000 {
		return "", wrong
	}
	i, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		return "", wrong
	}
	var out bytes.Buffer
	if err = (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&out, i); err != nil {
		return "", wrong
	}
	return base64.StdEncoding.EncodeToString(out.Bytes()), nil
}

func (a *App) logoFile(w http.ResponseWriter, r *http.Request) {
	var b []byte
	a.st.view(func(s *State) { b = s.logo() })
	tag := logoTag(b)
	if b == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("ETag", `"logo`+tag+`"`)
	if r.Header.Get("If-None-Match") == `"logo`+tag+`"` {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Write(b)
}

var logoImg = regexp.MustCompile(`<img src="/web/logo\.png"[^>]*>`)

// page sert une page de l'application ; sans logo, rien n'est affiché à sa place.
func (a *App) page(name string) http.HandlerFunc {
	b, err := web.ReadFile("web/" + name)
	if err != nil {
		panic(err)
	}
	bare := logoImg.ReplaceAll(b, []byte("<span></span>"))
	bare = bytes.Replace(bare, []byte(`<link rel="icon" href="/web/logo.png">`), []byte(`<link rel="icon" href="data:,">`), 1)
	return func(w http.ResponseWriter, r *http.Request) {
		none := false
		a.st.view(func(s *State) { none = len(s.logo()) == 0 })
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		if none {
			w.Write(bare)
		} else {
			w.Write(b)
		}
	}
}
