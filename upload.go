package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
)

func runUpload(args []string) error {
	// Los valores del YAML son los valores por defecto; las opciones de la línea de comandos mandan.
	conf, err := loadFileConfig(args)
	if err != nil {
		return err
	}

	fs := flag.NewFlagSet("upload", flag.ExitOnError)
	fs.String("config", "", "ruta al fichero de configuración YAML (por defecto busca "+configFileName+")")
	folder := fs.String("folder", conf.Upload.Folder,
		"carpeta de Drive destino: ID, enlace o ruta como /Proyectos/Backups (por defecto, la raíz de Mi unidad)")
	name := fs.String("name", conf.Upload.Name, "nombre del fichero en Drive (por defecto, el del fichero local)")
	var force bool
	fs.BoolVar(&force, "y", conf.Upload.Overwrite, "sobrescribir sin preguntar si ya existe en Drive")
	fs.BoolVar(&force, "force", conf.Upload.Overwrite, "igual que -y")
	credsPath := fs.String("credentials", conf.localPath(conf.Credentials), "ruta al credentials.json del cliente OAuth de Google")
	fs.Usage = func() {
		fmt.Fprintf(os.Stderr, `gdrive-dl %s - sube un fichero a Google Drive

Uso:
  gdrive-dl upload [opciones] [fichero local]

Si no se indica el fichero, se usa "upload.file" de %s.
Si ya hay un fichero con el mismo nombre en la carpeta destino, se sobrescribe su
contenido (conserva el mismo ID, enlace y permisos de compartición). Pregunta antes,
salvo con -y. Las carpetas de la ruta que no existan se crean.

Ejemplos:
  gdrive-dl upload informe.zip
  gdrive-dl upload -folder /Proyectos/Backups -y informe.zip
  gdrive-dl upload -folder https://drive.google.com/drive/folders/1XyZ... informe.zip

Opciones:
`, version, configFileName)
		fs.PrintDefaults()
	}

	pos, err := parseArgs(fs, args)
	if err != nil {
		return err
	}
	if len(pos) == 0 && conf.Upload.File != "" {
		pos = []string{conf.localPath(conf.Upload.File)}
	}
	if len(pos) != 1 {
		fs.Usage()
		os.Exit(2)
	}
	localPath := pos[0]

	f, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if fi.IsDir() {
		return fmt.Errorf("%s es una carpeta; comprímela en un .zip para subirla", localPath)
	}

	remoteName := *name
	if remoteName == "" {
		remoteName = filepath.Base(localPath)
	}
	if *folder != "" && !isDrivePath(*folder) {
		if _, err := parseFileID(*folder); err != nil {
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

	st.next("Autenticando con Google...")
	tok, err := getToken(ctx, cfg, driveFullScope)
	if err != nil {
		return err
	}

	dest := *folder
	if dest == "" {
		dest = "/"
	}
	st.next("Buscando %q en %s...", remoteName, dest)
	parentID := "root"
	if *folder != "" {
		if parentID, err = resolveTarget(ctx, tok, *folder, true, true); err != nil {
			return err
		}
	}
	existing, err := findChildren(ctx, tok, parentID, remoteName, false)
	if err != nil {
		return err
	}
	targetID := ""
	if len(existing) > 0 {
		if len(existing) > 1 {
			fmt.Fprintf(os.Stderr, "  Aviso: hay %d ficheros llamados %q; se usará el modificado más recientemente (%s)\n",
				len(existing), remoteName, existing[0].ID)
		}
		if err := askOverwrite(fmt.Sprintf("%q ya existe en Drive", remoteName), force); err != nil {
			return err
		}
		targetID = existing[0].ID
	}

	action := "Subiendo"
	if targetID != "" {
		action = "Sobrescribiendo"
	}
	st.next("%s %q (%s)", action, remoteName, humanBytes(fi.Size()))
	res, err := uploadFile(ctx, tok, f, fi.Size(), remoteName, parentID, targetID)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Listo. ID: %s\n  https://drive.google.com/file/d/%s/view\n", res.ID, res.ID)
	return nil
}

// uploadFile usa la subida "resumable" de Drive: una petición crea la sesión de subida
// y otra envía el contenido. Con existingID se actualiza ese fichero en lugar de crear otro.
func uploadFile(ctx context.Context, tok *token, r io.Reader, size int64, name, parentID, existingID string) (*driveFile, error) {
	meta := map[string]any{"name": name}
	method, u := http.MethodPost, driveUploadAPI
	if existingID == "" {
		meta["parents"] = []string{parentID}
	} else {
		method, u = http.MethodPatch, driveUploadAPI+"/"+url.PathEscape(existingID)
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	ctype := mime.TypeByExtension(filepath.Ext(name))
	if ctype == "" {
		ctype = "application/octet-stream"
	}

	params := url.Values{"uploadType": {"resumable"}, "supportsAllDrives": {"true"}, "fields": {"id,name"}}
	h := http.Header{}
	h.Set("Content-Type", "application/json; charset=UTF-8")
	h.Set("X-Upload-Content-Type", ctype)
	h.Set("X-Upload-Content-Length", strconv.FormatInt(size, 10))
	resp, err := apiDo(ctx, tok, method, u+"?"+params.Encode(), bytes.NewReader(metaJSON), -1, h)
	if err != nil {
		return nil, err
	}
	resp.Body.Close()
	session := resp.Header.Get("Location")
	if session == "" {
		return nil, errors.New("Drive no devolvió la URL de subida")
	}

	p := &progress{total: size}
	var body io.Reader = http.NoBody
	if size > 0 {
		body = io.TeeReader(r, p)
	}
	h = http.Header{}
	h.Set("Content-Type", ctype)
	resp, err = apiDo(ctx, tok, http.MethodPut, session, body, size, h)
	p.finish()
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var f driveFile
	if err := json.NewDecoder(resp.Body).Decode(&f); err != nil {
		return nil, fmt.Errorf("respuesta inválida de Drive: %w", err)
	}
	return &f, nil
}
