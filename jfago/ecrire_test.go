package jfago

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/timshannon/badgerhold/v4"
)

// Fabrique une base jfa-go d'essai. ESSAI_BASE : dossier à créer, ESSAI_COMPTES : {"nom": "identifiant Jellyfin"}, BASE_JFA : base d'où copier les profils.
func TestWriteSample(t *testing.T) {
	dir := os.Getenv("ESSAI_BASE")
	if dir == "" {
		t.Skip("ESSAI_BASE absent")
	}
	ids := map[string]string{}
	if err := json.Unmarshal([]byte(os.Getenv("ESSAI_COMPTES")), &ids); err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	src := filepath.Join(os.Getenv("BASE_JFA"), "db")
	l, err := os.ReadDir(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range l {
		if f.Name() == "LOCK" {
			continue
		}
		r, _ := os.Open(filepath.Join(src, f.Name()))
		w, _ := os.Create(filepath.Join(tmp, f.Name()))
		io.Copy(w, r)
		r.Close()
		w.Close()
	}
	d, err := Read(tmp)
	if err != nil {
		t.Fatal(err)
	}
	o := badgerhold.DefaultOptions
	o.Dir, o.ValueDir, o.Logger = dir, dir, nil
	h, err := badgerhold.Open(o)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	put := func(k string, v any) {
		if err := h.Upsert(k, v); err != nil {
			t.Fatal(err)
		}
	}
	for n, id := range ids {
		put(id, &EmailAddress{Addr: n + "@exemple.fr", Contact: true, Admin: n == "tom", JellyfinID: id})
	}
	put("disparu", &EmailAddress{Addr: "disparu@exemple.fr", JellyfinID: "disparu"})
	put(ids["lea"], &UserExpiry{JellyfinID: ids["lea"], Expiry: time.Now().Add(20 * 24 * time.Hour)})
	for _, p := range d.Profiles {
		p.Name, p.FromUser = "Famille", "modele"
		put(p.Name, &p)
	}
	put("anciencodejfago", &Invite{Code: "anciencodejfago", Label: "Ancienne invitation", Created: time.Now(), RemainingUses: 2, ValidTill: time.Now().Add(72 * time.Hour), Profile: "Famille"})
	put("WelcomeEmail", &CustomContent{Name: "WelcomeEmail", Enabled: true, Content: "# Bienvenue\n\n<center>**{username}**, ton compte est prêt.</center>\n\n{jellyfinURL}"})
	put("Travaux", &announcementTemplate{Name: "Travaux", Subject: "Travaux", Message: "Bonjour **{username}**"})
	put("a1", &Activity{ID: "a1", Type: 0, UserID: ids["lea"], Value: "lea", SourceType: 3, Time: time.Now().Add(-time.Hour)})
}
