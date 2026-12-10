package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
)

func runDownload(args []string) error {
	// Los valores del YAML son los valores por defecto; las opciones de la línea de comandos mandan.
	conf, err := loadFileConfig(args)
	if err != nil {
		return err
	}
	defOut := conf.localPath(conf.Download.Output)
	if defOut == "" {
		defOut = "."
	}

	fs := flag.NewFlagSet("download", flag.ExitOnError)
	fs.String("config", "", "ruta al fichero de configuración YAML (por defecto busca "+configFileName+")")
	outDir := fs.String("o", defOut, "carpeta de destino")
	unzip := fs.Bool("unzip", conf.Download.Unzip, "descomprimir el fichero descargado (debe ser un .zip)")
	rmZip := fs.Bool("rm-zip", conf.Download.RmZip, "borrar el .zip tras descomprimirlo (requiere -unzip)")
	var force bool
	fs.BoolVar(&force, "y", conf.Download.Overwrite, "sobrescribir ficheros existentes sin preguntar")
	fs.BoolVar(&force, "force", conf.Download.Overwrite, "igual que -y")
	credsPath := fs.String("credentials", conf.localPath(conf.Credentials), "ruta al credentials.json del cliente OAuth de Google")
	logout := fs.Bool("logout", false, "borrar la sesión guardada y salir")
	showVersion := fs.Bool("version", false, "mostrar la versión y salir")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, `gdrive-dl %s - descarga un fichero de Google Drive

Uso:
  gdrive-dl [download] [opciones] [ID, enlace o ruta de Drive]
  gdrive-dl upload -h          (para subir ficheros)

Si no se indica el fichero, se usa "download.file" de %s.

Ejemplos:
  gdrive-dl https://drive.google.com/file/d/1AbC.../view
  gdrive-dl -unzip -o ./datos /Proyectos/Backups/datos.zip
  gdrive-dl -unzip -rm-zip -y 1AbC...

Opciones:
`, version, configFileName)
		fs.PrintDefaults()
	}

	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 && conf.Download.File != "" {
		pos = []string{conf.Download.File}
	}
	switch {
	case *showVersion:
		fmt.Println(version)
		return nil
	case *logout:
		if err := deleteToken(); err != nil {
			return err
		}
		fmt.Fprintln(os.Stderr, "Sesión borrada.")
		return nil
	case len(pos) != 1:
		fs.Usage()
		os.Exit(2)
	case *rmZip && !*unzip:
		return errors.New("-rm-zip solo tiene sentido junto con -unzip")
	}

	target := pos[0]
	if !isDrivePath(target) {
		if _, err := parseFileID(target); err != nil {
			return err
		}
	}
	cfg, err := loadClientConfig(*credsPath, conf.ClientID, conf.ClientSecret)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	st := &stepper{total: 3}
	if *unzip {
		st.total = 4
	}

	st.next("Autenticando con Google...")
	tok, err := getToken(ctx, cfg, driveReadScope)
	if err != nil {
		return err
	}

	st.next("Consultando %s...", target)
	fileID, err := resolveTarget(ctx, tok, target, false, false)
	if err != nil {
		return err
	}
	meta, err := getFileMeta(ctx, tok, fileID)
	if err != nil {
		return err
	}
	if strings.HasPrefix(meta.MimeType, "application/vnd.google-apps.") {
		return fmt.Errorf("%q es un documento nativo de Google (%s), no un fichero descargable", meta.Name, meta.MimeType)
	}

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		return err
	}
	dest := filepath.Join(*outDir, sanitizeName(meta.Name, fileID))
	if err := confirmOverwrite(dest, force); err != nil {
		return err
	}

	st.next("Descargando %q (%s) en %s", meta.Name, humanBytes(meta.Size), dest)
	if err := downloadFile(ctx, tok, fileID, dest, meta.Size); err != nil {
		return err
	}

	if *unzip {
		extractDir := strings.TrimSuffix(dest, filepath.Ext(dest))
		if extractDir == dest {
			extractDir += "_extraido"
		}
		if err := confirmOverwrite(extractDir, force); err != nil {
			return err
		}
		st.next("Descomprimiendo en %s", extractDir)
		n, err := unzipFile(dest, extractDir)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "  %d ficheros extraídos\n", n)
		if *rmZip {
			if err := os.Remove(dest); err != nil {
				return err
			}
			fmt.Fprintln(os.Stderr, "  zip borrado:", dest)
		}
	}
	fmt.Fprintln(os.Stderr, "Listo.")
	return nil
}
