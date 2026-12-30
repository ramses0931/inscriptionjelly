package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Un faux registre vérifie les empreintes, l'ordre d'envoi et que « latest » désigne les deux processeurs.
func TestPush(t *testing.T) {
	blobs, mans, tags := map[string][]byte{}, map[string][]byte{}, []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		p := r.URL.Path
		if p == "/token" {
			if u, s, _ := r.BasicAuth(); u != "moi" || s != "jeton" {
				w.WriteHeader(401)
				return
			}
			_, _ = w.Write([]byte(`{"token":"T"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer T" {
			w.WriteHeader(401)
			return
		}
		last := p[strings.LastIndex(p, "/")+1:]
		switch {
		case r.Method == "HEAD":
			if blobs[last] == nil {
				w.WriteHeader(404)
			}
		case r.Method == "POST":
			w.Header().Set("Location", "/envoi?etat=1")
			w.WriteHeader(202)
		case p == "/envoi":
			d := r.URL.Query().Get("digest")
			if sum(b) != d || r.URL.Query().Get("etat") != "1" {
				t.Error("empreinte", d)
			}
			blobs[d] = b
			w.WriteHeader(201)
		default:
			var x struct {
				Config    struct{ Digest string }
				Layers    []struct{ Digest string }
				Manifests []struct{ Digest string }
			}
			_ = json.Unmarshal(b, &x)
			for _, l := range x.Layers {
				if blobs[l.Digest] == nil || blobs[x.Config.Digest] == nil {
					t.Error("morceau absent")
				}
			}
			for _, l := range x.Manifests {
				if mans[l.Digest] == nil {
					t.Error("image absente")
				}
			}
			mans[last] = b
			if len(x.Manifests) == 2 {
				tags = append(tags, last)
			}
			w.WriteHeader(201)
		}
	}))
	defer srv.Close()
	h := &hub{registry: srv.URL, auth: srv.URL, repo: "moi/x", user: "moi", secret: "faux"}
	if h.login() == nil {
		t.Fatal("jeton faux accepté")
	}
	h.secret = "jeton"
	if err := h.login(); err != nil {
		t.Fatal(err)
	}
	if err := h.push(map[string][]byte{"amd64": []byte("a"), "arm64": []byte("b")}, []byte("l"), "1.0", time.Now()); err != nil {
		t.Fatal(err)
	}
	if strings.Join(tags, " ") != "1.0 latest" || len(blobs) != 4 {
		t.Fatal(tags, len(blobs))
	}
}
