package main

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// unzipFile extrae src en destDir y devuelve cuántos ficheros ha escrito.
// Rechaza entradas que intenten salir de destDir ("zip slip") y omite los enlaces simbólicos.
func unzipFile(src, destDir string) (int, error) {
	r, err := zip.OpenReader(src)
	if err != nil {
		return 0, fmt.Errorf("%s no es un zip válido: %w", filepath.Base(src), err)
	}
	defer r.Close()

	root, err := filepath.Abs(destDir)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return 0, err
	}

	var total int64
	files := 0
	for _, f := range r.File {
		if f.Mode().IsRegular() {
			total += int64(f.UncompressedSize64)
			files++
		}
	}
	p := &progress{total: total}
	defer p.finish()

	count := 0
	for _, f := range r.File {
		target := filepath.Join(root, f.Name)
		if target != root && !strings.HasPrefix(target, root+string(os.PathSeparator)) {
			return count, fmt.Errorf("entrada peligrosa en el zip (sale de la carpeta destino): %q", f.Name)
		}
		mode := f.Mode()
		switch {
		case mode.IsDir():
			if err := os.MkdirAll(target, 0o755); err != nil {
				return count, err
			}
		case mode&os.ModeSymlink != 0:
			fmt.Fprintf(os.Stderr, "  omitido enlace simbólico: %s\n", f.Name)
		default:
			p.extra = fmt.Sprintf("%d/%d ficheros", count+1, files)
			if err := extractOne(f, target, p); err != nil {
				return count, fmt.Errorf("%s: %w", f.Name, err)
			}
			count++
		}
	}
	return count, nil
}

func extractOne(f *zip.File, target string, p *progress) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	perm := f.Mode().Perm()
	if perm == 0 {
		perm = 0o644
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(io.MultiWriter(out, p), rc); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if !f.Modified.IsZero() {
		_ = os.Chtimes(target, f.Modified, f.Modified)
	}
	return nil
}
