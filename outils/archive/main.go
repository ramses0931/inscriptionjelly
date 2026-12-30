// archive <programme> <sortie.tar.gz> : range le programme avec le droit d'exécution, que Windows ne connaît pas.
package main

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"time"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func main() {
	b, err := os.ReadFile(os.Args[1])
	check(err)
	f, err := os.Create(os.Args[2])
	check(err)
	z := gzip.NewWriter(f)
	t := tar.NewWriter(z)
	check(t.WriteHeader(&tar.Header{Name: "inscriptions", Mode: 0o755, Size: int64(len(b)), ModTime: time.Now(), Typeflag: tar.TypeReg}))
	_, err = t.Write(b)
	check(err)
	check(t.Close())
	check(z.Close())
	check(f.Close())
}
