// Command unzipone extracts the single entry whose base name matches from a
// zip (build scripts only): unzipone <zip> <name> <out>.
package main

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path"
)

func main() {
	zr, err := zip.OpenReader(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if path.Base(f.Name) != os.Args[2] {
			continue
		}
		src, err := f.Open()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		dst, err := os.Create(os.Args[3])
		if err == nil {
			_, err = io.Copy(dst, src)
			if cerr := dst.Close(); err == nil {
				err = cerr
			}
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	fmt.Fprintln(os.Stderr, os.Args[2], "not found in", os.Args[1])
	os.Exit(1)
}
