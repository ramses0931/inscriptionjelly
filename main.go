// Inscriptions : invitations et gestion des comptes Jellyfin. Inspiré de jfa-go, de Harvey Tindall (licence MIT).
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
	_ "time/tzdata"

	_ "golang.org/x/crypto/x509roots/fallback"
)

const version = "1.5.0"

var buildID = fmt.Sprint(time.Now().Unix())

func logf(f string, a ...any) {
	fmt.Println(time.Now().Format("2006-01-02 15:04:05"), fmt.Sprintf(f, a...))
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func main() {
	port := env("PORT", "8058")
	if len(os.Args) > 1 && os.Args[1] == "sante" {
		c := http.Client{Timeout: 4 * time.Second}
		r, err := c.Get("http://127.0.0.1:" + port + "/sante")
		if err != nil || r.StatusCode != 200 {
			os.Exit(1)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := adopt(env("DATA", "/data"))
	if err == nil {
		err = run(ctx, env("DATA", "/data"), env("IMPORT", "/import"), ":"+port)
	}
	if err != nil {
		logf("ARRÊT : %v", err)
		time.Sleep(5 * time.Second) // évite une boucle de redémarrage trop rapide
		os.Exit(1)
	}
}

func run(ctx context.Context, data, imp, addr string) error {
	st, err := openStore(data)
	if err != nil {
		return err
	}
	for st.s == nil {
		if _, e := os.Stat(filepath.Join(imp, "config.ini")); errors.Is(e, os.ErrNotExist) {
			if err = install(ctx, st, addr); err != nil || st.s == nil {
				return err // arrêt demandé avant la fin de l'installation
			}
			break
		}
		logf("premier démarrage : reprise de jfa-go depuis %s", imp)
		if err = importJfa(st, imp); err == nil {
			st.view(func(s *State) {
				for _, l := range s.Report {
					logf("reprise : %s", l)
				}
			})
			break
		}
		logf("reprise impossible, nouvel essai dans 30 secondes : %v", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(30 * time.Second):
		}
	}
	st.takeLogo()
	a := &App{st: st, jf: newJF(st), auth: newAuth()}
	a.mail = &Mailer{st: st, plain: os.Getenv("FAUX_SMTP"), plainIMAP: os.Getenv("FAUX_IMAP")}
	a.pause = 10 * time.Second
	if v, err := time.ParseDuration(os.Getenv("PAUSE_MAILS")); err == nil { // pour les essais
		a.pause = v
	}
	go a.daemon(ctx)
	go a.sender(ctx)
	go a.watch(ctx)
	a.tags = env("MAJ_ADRESSE", tagsURL)
	a.notes = env("NOTES_ADRESSE", notesURL)
	go a.updates(ctx)
	srv := &http.Server{Addr: addr, Handler: a.routes(), ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 120 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32 << 10}
	go func() {
		<-ctx.Done()
		c, end := context.WithTimeout(context.Background(), 8*time.Second)
		defer end()
		srv.Shutdown(c)
	}()
	logf("inscriptions %s écoute sur %s", version, addr)
	if err = srv.ListenAndServe(); err != http.ErrServerClosed {
		return err
	}
	end := make(chan bool)
	go func() { a.bg.Wait(); close(end) }() // laisse finir le mail en cours
	select {
	case <-end:
	case <-time.After(8 * time.Second):
	}
	return nil
}
