package main

import (
	"archive/zip"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseFileID(t *testing.T) {
	const id = "1AbCdEfGhIjKlMnOpQrStUvWxYz_-0"
	ok := []string{
		id,
		"https://drive.google.com/file/d/" + id + "/view?usp=sharing",
		"https://drive.google.com/open?id=" + id,
		"https://drive.google.com/uc?export=download&id=" + id,
		"https://drive.google.com/drive/folders/" + id,
		"https://drive.google.com/drive/u/0/folders/" + id,
	}
	for _, s := range ok {
		got, err := parseFileID(s)
		if err != nil || got != id {
			t.Errorf("parseFileID(%q) = %q, %v", s, got, err)
		}
	}
	for _, s := range []string{"", "corto", "https://example.com/nada"} {
		if _, err := parseFileID(s); err == nil {
			t.Errorf("parseFileID(%q) debería fallar", s)
		}
	}
}

func TestIsDrivePath(t *testing.T) {
	cases := map[string]bool{
		"/Proyectos/Backups":                     true,
		"/datos.zip":                             true,
		"Proyectos/datos.zip":                    true,
		"1AbCdEfGhIjKlMnOpQrStUvWxYz":            false,
		"https://drive.google.com/file/d/x/view": false,
	}
	for s, want := range cases {
		if got := isDrivePath(s); got != want {
			t.Errorf("isDrivePath(%q) = %v", s, got)
		}
	}
	if got := splitDrivePath("/ a //b/ c.zip/"); !reflect.DeepEqual(got, []string{"a", "b", "c.zip"}) {
		t.Errorf("splitDrivePath = %q", got)
	}
}

func TestHasScope(t *testing.T) {
	if !hasScope(driveFullScope, driveReadScope) || !hasScope("openid "+driveReadScope, driveReadScope) {
		t.Error("debería cubrir el permiso")
	}
	if hasScope(driveReadScope, driveFullScope) || hasScope("", driveReadScope) {
		t.Error("no debería cubrir el permiso")
	}
}

func writeFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestReadFileConfig(t *testing.T) {
	dir := t.TempDir()
	p := writeFile(t, filepath.Join(dir, "gdrive-dl.yaml"), "\ufeff# comentario\n"+
		"credentials: creds.json   # ruta relativa\n"+
		"client_id: \"abc # no es comentario\"\n"+
		"client_secret: 'it''s'\n"+
		"---\n"+
		"download:\n"+
		"  file: /Proyectos/Backups/datos.zip\n"+
		"  output: ./descargas\n"+
		"  unzip: yes\n"+
		"  overwrite: false\n"+
		"\n"+
		"upload:\n"+
		"  folder: \"/Mis cosas/Backups\"\n"+
		"  overwrite: true\n")
	c, err := readFileConfig(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.ClientID != "abc # no es comentario" || c.ClientSecret != "it's" {
		t.Errorf("comillas mal leídas: %q %q", c.ClientID, c.ClientSecret)
	}
	if c.Download.File != "/Proyectos/Backups/datos.zip" || !c.Download.Unzip || c.Download.Overwrite {
		t.Errorf("download mal leído: %+v", c.Download)
	}
	if c.Upload.Folder != "/Mis cosas/Backups" || !c.Upload.Overwrite {
		t.Errorf("upload mal leído: %+v", c.Upload)
	}
	if got := c.localPath(c.Credentials); got != filepath.Join(dir, "creds.json") {
		t.Errorf("localPath = %q", got)
	}
	if got := c.localPath(c.Download.Output); got != filepath.Join(dir, "descargas") {
		t.Errorf("localPath = %q", got)
	}
}

func TestReadFileConfigErrors(t *testing.T) {
	cases := map[string]string{
		"clave desconocida":  "download:\n  outptu: x\n",
		"tabuladores":        "download:\n\toutput: x\n",
		"sangría inesperada": "  output: x\n",
		"clave repetida":     "credentials: a\ncredentials: b\n",
		"se esperaba true":   "download:\n  unzip: quizas\n",
		"comillas":           "client_id: \"abc\n",
	}
	for want, content := range cases {
		p := writeFile(t, filepath.Join(t.TempDir(), "c.yaml"), content)
		if _, err := readFileConfig(p); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: error = %v, se esperaba que contuviera %q", content, err, want)
		}
	}
}

func TestConfigPathFromArgs(t *testing.T) {
	cases := map[string][]string{
		"a.yaml": {"-y", "-config", "a.yaml", "x"},
		"b.yaml": {"--config=b.yaml"},
		"":       {"-o", "config"},
	}
	for want, args := range cases {
		if got := configPathFromArgs(args); got != want {
			t.Errorf("configPathFromArgs(%q) = %q", args, got)
		}
	}
}

func TestParseArgsInterspersed(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	y := fs.Bool("y", false, "")
	o := fs.String("o", ".", "")
	pos, err := parseArgs(fs, []string{"enlace", "-y", "-o", "dir"})
	if err != nil || !*y || *o != "dir" || !reflect.DeepEqual(pos, []string{"enlace"}) {
		t.Errorf("pos=%q y=%v o=%q err=%v", pos, *y, *o, err)
	}
}

func makeZip(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	for name, content := range files {
		fw, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		fw.Write([]byte(content))
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

func TestUnzip(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "datos.zip")
	makeZip(t, zp, map[string]string{"a.txt": "hola", "sub/b.txt": "mundo", "vacia/": ""})
	n, err := unzipFile(zp, filepath.Join(dir, "datos"))
	if err != nil || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "datos", "sub", "b.txt"))
	if string(b) != "mundo" {
		t.Errorf("contenido = %q", b)
	}
}

func TestUnzipRejectsZipSlip(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "malo.zip")
	makeZip(t, zp, map[string]string{"../fuera.txt": "x"})
	if _, err := unzipFile(zp, filepath.Join(dir, "out")); err == nil {
		t.Fatal("debería rechazar ../fuera.txt")
	}
	if _, err := os.Stat(filepath.Join(dir, "fuera.txt")); err == nil {
		t.Fatal("se escribió fuera de la carpeta destino")
	}
}

func TestSanitizeName(t *testing.T) {
	cases := map[string]string{
		`a:b/c?.zip`: "a_b_c_.zip",
		"..":         "fallback",
		"  ":         "fallback",
		"datos.zip.": "datos.zip",
	}
	for in, want := range cases {
		if got := sanitizeName(in, "fallback"); got != want {
			t.Errorf("sanitizeName(%q) = %q, quiero %q", in, got, want)
		}
	}
}
