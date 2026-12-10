// gdrive-dl descarga ficheros de Google Drive (y opcionalmente los descomprime) o los sube,
// pidiendo permiso con OAuth en el navegador. Solo usa la librería estándar de Go.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"
)

var version = "dev"

func main() {
	args := os.Args[1:]
	cmd := "download"
	if len(args) > 0 {
		switch args[0] {
		case "download", "upload":
			cmd, args = args[0], args[1:]
		case "help", "-h", "-help", "--help":
			usage()
			return
		}
	}
	var err error
	if cmd == "upload" {
		err = runUpload(args)
	} else {
		err = runDownload(args)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `gdrive-dl %s - descarga y sube ficheros de Google Drive

Uso:
  gdrive-dl [download] [opciones] [ID, enlace o ruta de Drive]
  gdrive-dl upload [opciones] [fichero local]

Ejecuta "gdrive-dl download -h" o "gdrive-dl upload -h" para ver las opciones.
`, version)
}

// parseArgs permite mezclar opciones y argumentos en cualquier orden
// (el paquete flag se detiene en el primer argumento que no es una opción).
func parseArgs(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

// stepper imprime "[n/total] mensaje" para que se vea en qué fase va el proceso.
type stepper struct{ n, total int }

func (s *stepper) next(format string, a ...any) {
	s.n++
	fmt.Fprintf(os.Stderr, "[%d/%d] %s\n", s.n, s.total, fmt.Sprintf(format, a...))
}

// confirmOverwrite deja seguir si path no existe en disco; si existe, aplica askOverwrite.
func confirmOverwrite(path string, force bool) error {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return askOverwrite(path+" ya existe", force)
}

// askOverwrite pregunta al usuario si sobrescribir, salvo con force (-y).
// Si no hay terminal interactiva (scripts, CI), falla pidiendo -y.
func askOverwrite(what string, force bool) error {
	if force {
		return nil
	}
	if fi, err := os.Stdin.Stat(); err != nil || fi.Mode()&os.ModeCharDevice == 0 {
		return fmt.Errorf("%s (usa -y para sobrescribir sin preguntar)", what)
	}
	fmt.Fprintf(os.Stderr, "%s. ¿Sobrescribir? [s/N]: ", what)
	answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "s", "si", "sí", "y", "yes":
		return nil
	}
	return errors.New("cancelado por el usuario")
}
