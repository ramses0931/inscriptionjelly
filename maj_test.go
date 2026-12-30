package main

import (
	"context"
	"net/http"
	"net/http/httptest"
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
	go e.a.updates(ctx, srv.URL)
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
	code = 500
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
