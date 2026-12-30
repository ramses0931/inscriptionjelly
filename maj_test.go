package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	for _, x := range []struct {
		a, b string
		ok   bool
	}{{"1.3.2", "1.3.1", true}, {"1.10.0", "1.9.9", true}, {"2.0.0", "1.9.9", true}, {"1.3.1", "1.3.1", false}, {"1.3.0", "1.3.1", false}, {"latest", "1.3.1", false}, {"9.9.9-test", "1.3.1", false}} {
		if newer(x.a, x.b) != x.ok {
			t.Error(x)
		}
	}
}

func TestUpdateNotice(t *testing.T) {
	e := setup(t)
	body, code := `{"results":[{"name":"latest","digest":"b"},{"name":"99.2.0","digest":"a"},{"name":"99.10.0","digest":"b"},{"name":"99.11.0","digest":"c"},{"name":"<b>","digest":"b"}]}`, 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	chef := e.login("chef", "Motdepasse1", "9.9.9.3")
	if u := chef.want(200, "GET", "admin/state", nil)["update"]; u != "" {
		t.Fatal(u)
	}
	ctx, stop := context.WithCancel(context.Background())
	e.a.tags = srv.URL
	go e.a.updates(ctx)
	for i := 0; i < 100 && e.a.update.Load() == nil; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	if u := chef.want(200, "GET", "admin/state", nil)["update"]; u != "99.10.0" {
		t.Fatal(u)
	}
	if u := chef.want(200, "GET", "admin/update", nil)["update"]; u != "99.10.0" {
		t.Fatal(u)
	}
	(&cli{e: e, ip: "9.9.9.8"}).want(401, "GET", "admin/update", nil)
	for _, body = range []string{
		`{"results":[{"name":"latest","digest":"a"},{"name":"99.0.0","digest":"b"}]}`, // publication en cours
		`{"results":[{"name":"99.0.0","digest":""}]}`,
	} {
		if v, err := latest(context.Background(), srv.URL); v != "" || err != nil {
			t.Fatal(v, err)
		}
	}
	body = `{"results":[{"name":"latest","digest":"a"},{"name":"` + version + `","digest":"a"},{"name":"0.0.1","digest":"a"}]}`
	if v, err := latest(context.Background(), srv.URL); v != "" || err != nil {
		t.Fatal(v, err)
	}
	// vérification à la demande : le résultat est retenu, une panne ne l'efface pas
	if u := chef.want(200, "POST", "admin/update", M{})["update"]; u != "" {
		t.Fatal(u)
	}
	body = `{"results":[{"name":"latest","digest":"a"},{"name":"99.3.0","digest":"a"}]}`
	if u := chef.want(200, "POST", "admin/update", M{})["update"]; u != "99.3.0" {
		t.Fatal(u)
	}
	(&cli{e: e, ip: "9.9.9.8"}).want(401, "POST", "admin/update", M{})
	code = 500
	chef.want(400, "POST", "admin/update", M{})
	if u := chef.want(200, "GET", "admin/state", nil)["update"]; u != "99.3.0" {
		t.Fatal(u)
	}
	if _, err := latest(context.Background(), srv.URL); err == nil {
		t.Fatal("erreur ignorée")
	}
}

// La page demande toute seule s'il y a une mise à jour : cela ne doit pas empêcher la session d'expirer.
func TestUpdateKeepsIdle(t *testing.T) {
	a, w := newAuth(), httptest.NewRecorder()
	a.open(w, httptest.NewRequest("GET", "/", nil), "u")
	at := func(path string) time.Time {
		r := httptest.NewRequest("GET", path, nil)
		r.AddCookie(w.Result().Cookies()[0])
		s, _ := a.get(r, time.Hour)
		return s.at
	}
	for _, s := range a.sessions {
		s.at = s.at.Add(-time.Minute)
	}
	first := at(quietPath)
	if !at(quietPath).Equal(first) || !at("/api/admin/state").After(first) {
		t.Fatal("durée d'inactivité mal comptée")
	}
}

// Chaque version a sa note, en tête de NOUVEAUTES.md.
func TestReleaseNote(t *testing.T) {
	b, err := os.ReadFile("NOUVEAUTES.md")
	if err != nil {
		t.Fatal(err)
	}
	_, top, _ := strings.Cut(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n## ")
	note, _, _ := strings.Cut(top, "\n## ")
	if !strings.HasPrefix(note, version+" (") || !strings.Contains(note, "\n- ") {
		t.Fatalf("il manque la note de la version %s", version)
	}
}

// Seule la note de la version à télécharger est affichée.
func TestNews(t *testing.T) {
	e := setup(t)
	chef := e.login("chef", "Motdepasse1", "9.9.9.3")
	md, code := "# Titre\r\nintro\r\n## 9.1.0 (01/01/2027)\r\n\r\n**Nouveau**\r\n- **Un** : le `code` <b>\r\n\r\n**Amélioré**\r\n- Deux\r\n## 9.0.0 (01/12/2026)\r\n- Ancien\r\n", 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(code)
		_, _ = w.Write([]byte(md))
	}))
	defer srv.Close()
	e.a.notes = srv.URL
	chef.want(400, "GET", "admin/update/news", nil) // déjà à jour
	e.a.update.Store("9.1.0")
	n := chef.want(200, "GET", "admin/update/news", nil)
	if n["date"] != "01/01/2027" {
		t.Fatal(n["date"])
	}
	got, _ := json.Marshal(n["groups"])
	want, _ := json.Marshal([]map[string]any{{"name": "Nouveau", "items": []newsItem{{"Un", " : le code <b>"}}}, {"name": "Amélioré", "items": []newsItem{{"", "Deux"}}}})
	var x, y any
	_, _ = json.Unmarshal(got, &x), json.Unmarshal(want, &y)
	if !reflect.DeepEqual(x, y) {
		t.Fatalf("%s", got)
	}
	(&cli{e: e, ip: "9.9.9.8"}).want(401, "GET", "admin/update/news", nil)
	e.a.update.Store("9.2.0") // note pas encore en ligne
	chef.want(400, "GET", "admin/update/news", nil)
	code = 500
	chef.want(400, "GET", "admin/update/news", nil)
}
