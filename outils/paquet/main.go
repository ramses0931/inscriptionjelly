// paquet <dossier> <sortie.zip> : range un dossier dans un ZIP lisible par File Station (barres « / », dossiers vides gardés).
package main

import (
	"archive/zip"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func main() {
	root := filepath.Clean(os.Args[1])
	f, err := os.Create(os.Args[2])
	check(err)
	z := zip.NewWriter(f)
	check(filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		n, err := filepath.Rel(filepath.Dir(root), p)
		if err != nil {
			return err
		}
		h := &zip.FileHeader{Name: filepath.ToSlash(n), Method: zip.Deflate, Modified: time.Now()}
		if d.IsDir() {
			h.Name, h.Method = h.Name+"/", zip.Store
			h.SetMode(fs.ModeDir | 0o755)
			_, err = z.CreateHeader(h)
			return err
		}
		h.SetMode(0o644)
		w, err := z.CreateHeader(h)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err == nil {
			_, err = w.Write(b)
		}
		return err
	}))
	check(z.Close())
	check(f.Close())
}
