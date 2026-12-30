// publier <paquet.zip> <compte/nom> <version> <présentation.md> <docker-compose.yml> : met en ligne l'image Intel/AMD et ARM sur Docker Hub.
// Le jeton est lu sur l'entrée standard et n'est jamais écrit. Sans Docker : l'image est fabriquée ici, avec les programmes du paquet.
package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"
)

type m = map[string]any

const (
	tManifest = "application/vnd.docker.distribution.manifest.v2+json"
	tList     = "application/vnd.docker.distribution.manifest.list.v2+json"
	tConfig   = "application/vnd.docker.container.image.v1+json"
	tLayer    = "application/vnd.docker.image.rootfs.diff.tar.gzip"
)

type hub struct{ registry, auth, api, repo, user, secret, bearer string }

func sum(b []byte) string { return fmt.Sprintf("sha256:%x", sha256.Sum256(b)) }

func js(v any) []byte { b, _ := json.Marshal(v); return b }

func call(r *http.Request, want ...int) (*http.Response, []byte, error) {
	res, err := (&http.Client{Timeout: 5 * time.Minute}).Do(r)
	if err != nil {
		return nil, nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 64<<20))
	for _, w := range want {
		if res.StatusCode == w {
			return res, b, err
		}
	}
	if len(b) > 300 {
		b = b[:300]
	}
	return res, b, fmt.Errorf("%s %s : réponse %d %s", r.Method, r.URL.Host+r.URL.Path, res.StatusCode, b)
}

func (h *hub) login() error {
	r, _ := http.NewRequest("GET", h.auth+"/token?service=registry.docker.io&scope="+url.QueryEscape("repository:"+h.repo+":pull,push"), nil)
	r.SetBasicAuth(h.user, h.secret)
	_, b, err := call(r, 200)
	if err != nil {
		return errors.New("Docker Hub refuse ce jeton : " + err.Error())
	}
	var x struct{ Token string }
	if json.Unmarshal(b, &x); x.Token == "" {
		return errors.New("Docker Hub n'a pas ouvert de session")
	}
	h.bearer = x.Token
	return nil
}

func (h *hub) req(method, u string, body []byte) *http.Request {
	r, _ := http.NewRequest(method, u, bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+h.bearer)
	return r
}

func (h *hub) blob(b []byte) error {
	base, d := h.registry+"/v2/"+h.repo+"/blobs/", sum(b)
	if _, _, err := call(h.req("HEAD", base+d, nil), 200); err == nil {
		return nil
	}
	res, _, err := call(h.req("POST", base+"uploads/", nil), 202)
	if err != nil {
		return err
	}
	u, err := res.Request.URL.Parse(res.Header.Get("Location"))
	if err != nil {
		return err
	}
	q := u.Query()
	q.Set("digest", d)
	u.RawQuery = q.Encode()
	r := h.req("PUT", u.String(), b)
	r.Header.Set("Content-Type", "application/octet-stream")
	_, _, err = call(r, 201)
	return err
}

func (h *hub) manifest(tag, kind string, b []byte) error {
	r := h.req("PUT", h.registry+"/v2/"+h.repo+"/manifests/"+tag, b)
	r.Header.Set("Content-Type", kind)
	_, _, err := call(r, 201)
	return err
}

// layer range le programme et les licences dans une couche ; elle rend aussi l'empreinte du contenu non compressé.
func layer(prog, lic []byte, at time.Time) ([]byte, string) {
	var raw, out bytes.Buffer
	t := tar.NewWriter(&raw)
	for _, f := range []struct {
		n    string
		mode int64
		b    []byte
	}{{"inscriptions", 0o755, prog}, {"LICENCES.txt", 0o644, lic}} {
		_ = t.WriteHeader(&tar.Header{Name: f.n, Mode: f.mode, Size: int64(len(f.b)), ModTime: at, Typeflag: tar.TypeReg})
		_, _ = t.Write(f.b)
	}
	_ = t.Close()
	z := gzip.NewWriter(&out)
	_, _ = z.Write(raw.Bytes())
	_ = z.Close()
	return out.Bytes(), sum(raw.Bytes())
}

func (h *hub) push(prog map[string][]byte, lic []byte, version string, at time.Time) error {
	list := []m{}
	for _, arch := range []string{"amd64", "arm64"} {
		l, diff := layer(prog[arch], lic, at)
		pf := m{"architecture": arch, "os": "linux"}
		if arch == "arm64" {
			pf["variant"] = "v8"
		}
		c := js(m{"architecture": arch, "os": "linux", "created": at.Format(time.RFC3339), "rootfs": m{"type": "layers", "diff_ids": []string{diff}},
			"history": []m{{"created": at.Format(time.RFC3339), "created_by": "inscriptionjelly " + version}},
			"config":  m{"Entrypoint": []string{"/inscriptions"}, "ExposedPorts": m{"8058/tcp": m{}}, "WorkingDir": "/", "Labels": m{"org.opencontainers.image.title": "inscriptionjelly", "org.opencontainers.image.version": version}}})
		for _, b := range [][]byte{l, c} {
			if err := h.blob(b); err != nil {
				return err
			}
		}
		man := js(m{"schemaVersion": 2, "mediaType": tManifest, "config": m{"mediaType": tConfig, "size": len(c), "digest": sum(c)}, "layers": []m{{"mediaType": tLayer, "size": len(l), "digest": sum(l)}}})
		if err := h.manifest(sum(man), tManifest, man); err != nil {
			return err
		}
		list = append(list, m{"mediaType": tManifest, "size": len(man), "digest": sum(man), "platform": pf})
		fmt.Println("image", arch, "envoyée")
	}
	all := js(m{"schemaVersion": 2, "mediaType": tList, "manifests": list})
	for _, tag := range []string{version, "latest"} { // « latest » en dernier : il ne change que si tout le reste est en ligne
		if err := h.manifest(tag, tList, all); err != nil {
			return err
		}
		fmt.Println("version", tag, "en ligne")
	}
	return nil
}

func (h *hub) describe(text string) error {
	r, _ := http.NewRequest("POST", h.api+"/v2/auth/token", bytes.NewReader(js(m{"identifier": h.user, "secret": h.secret})))
	r.Header.Set("Content-Type", "application/json")
	_, b, err := call(r, 200)
	if err != nil {
		return err
	}
	var x struct {
		Token string `json:"access_token"`
	}
	_ = json.Unmarshal(b, &x)
	r, _ = http.NewRequest("PATCH", h.api+"/v2/repositories/"+h.repo+"/", bytes.NewReader(js(m{"full_description": text})))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+x.Token)
	_, _, err = call(r, 200)
	return err
}

func open(file string) (map[string][]byte, []byte, error) {
	z, err := zip.OpenReader(file)
	if err != nil {
		return nil, nil, err
	}
	defer z.Close()
	prog, lic := map[string][]byte{}, []byte(nil)
	for _, f := range z.File {
		n := path.Base(f.Name)
		if n != "LICENCES.txt" && !strings.HasPrefix(n, "programme-") {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return nil, nil, err
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			return nil, nil, err
		}
		if n == "LICENCES.txt" {
			lic = b
			continue
		}
		g, err := gzip.NewReader(bytes.NewReader(b))
		if err != nil {
			return nil, nil, err
		}
		t := tar.NewReader(g)
		if _, err = t.Next(); err != nil {
			return nil, nil, err
		}
		if b, err = io.ReadAll(t); err != nil {
			return nil, nil, err
		}
		prog[strings.TrimSuffix(strings.TrimPrefix(n, "programme-"), ".tar.gz")] = b
	}
	if len(prog["amd64"]) == 0 || len(prog["arm64"]) == 0 || len(lic) == 0 {
		return nil, nil, errors.New("le paquet est incomplet")
	}
	return prog, lic, nil
}

func run() error {
	if len(os.Args) != 6 {
		return errors.New("il manque des paramètres")
	}
	prog, lic, err := open(os.Args[1])
	if err != nil {
		return err
	}
	md, err := os.ReadFile(os.Args[4])
	if err != nil {
		return err
	}
	yml, err := os.ReadFile(os.Args[5])
	if err != nil {
		return err
	}
	s, err := io.ReadAll(io.LimitReader(os.Stdin, 1000))
	if err != nil {
		return err
	}
	h := &hub{registry: "https://registry-1.docker.io", auth: "https://auth.docker.io", api: "https://hub.docker.com", repo: os.Args[2], secret: strings.Trim(string(s), "\ufeff \r\n\t")}
	h.user, _, _ = strings.Cut(h.repo, "/")
	if h.secret == "" {
		return errors.New("aucun jeton")
	}
	if err = h.login(); err != nil {
		return err
	}
	if err = h.push(prog, lic, os.Args[3], time.Now().UTC().Truncate(time.Second)); err != nil {
		return err
	}
	if err = h.describe(strings.Replace(string(md), "@@YML@@", string(yml), 1)); err != nil {
		fmt.Println("L'image est en ligne. Seul le texte de présentation n'a pas changé : il se modifie sur la page du dépôt.")
	} else {
		fmt.Println("présentation enregistrée")
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Println("ERREUR :", err)
		os.Exit(1)
	}
	fmt.Println("TERMINÉ")
}
