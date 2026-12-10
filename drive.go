package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	driveFilesAPI  = "https://www.googleapis.com/drive/v3/files"
	driveUploadAPI = "https://www.googleapis.com/upload/drive/v3/files"
	folderMime     = "application/vnd.google-apps.folder"
)

type fileMeta struct {
	Name     string `json:"name"`
	MimeType string `json:"mimeType"`
	Size     int64  `json:"size,string"`
}

var fileIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{10,}$`)

// isDrivePath dice si s es una ruta dentro de "Mi unidad" (p.ej. /Proyectos/Backups/datos.zip)
// en lugar de un ID o un enlace.
func isDrivePath(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, "/") || (strings.Contains(s, "/") && !strings.Contains(s, "://"))
}

func splitDrivePath(p string) []string {
	var parts []string
	for _, s := range strings.Split(p, "/") {
		if s = strings.TrimSpace(s); s != "" {
			parts = append(parts, s)
		}
	}
	return parts
}

// resolveTarget convierte un ID, enlace o ruta de Drive en un ID.
// Con wantFolder, el último elemento de la ruta debe ser una carpeta; con create, se
// crean las carpetas que falten (requiere permiso de escritura).
func resolveTarget(ctx context.Context, tok *token, s string, wantFolder, create bool) (string, error) {
	if !isDrivePath(s) {
		return parseFileID(s)
	}
	parts := splitDrivePath(s)
	id := "root"
	for i, name := range parts {
		last := i == len(parts)-1
		folder := !last || wantFolder
		found, err := findChildren(ctx, tok, id, name, folder)
		if err != nil {
			return "", err
		}
		switch {
		case len(found) > 0:
			if len(found) > 1 {
				fmt.Fprintf(os.Stderr, "  Aviso: hay %d elementos llamados %q; se usa el modificado más recientemente\n", len(found), name)
			}
			id = found[0].ID
		case create && folder:
			fmt.Fprintf(os.Stderr, "  Creando carpeta %q en Drive\n", name)
			if id, err = createFolder(ctx, tok, id, name); err != nil {
				return "", err
			}
		default:
			return "", fmt.Errorf("no existe %q en Drive (ruta %s)", name, s)
		}
	}
	return id, nil
}

type driveFile struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	ModifiedTime string `json:"modifiedTime"`
}

// findChildren busca en la carpeta parentID los elementos con ese nombre exacto
// (solo carpetas si folder, solo ficheros si no), del más reciente al más antiguo.
func findChildren(ctx context.Context, tok *token, parentID, name string, folder bool) ([]driveFile, error) {
	esc := strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace
	op := "!="
	if folder {
		op = "="
	}
	q := fmt.Sprintf("name = '%s' and '%s' in parents and trashed = false and mimeType %s '%s'",
		esc(name), esc(parentID), op, folderMime)
	params := url.Values{
		"q":                         {q},
		"fields":                    {"files(id,name,modifiedTime)"},
		"orderBy":                   {"modifiedTime desc"},
		"pageSize":                  {"10"},
		"supportsAllDrives":         {"true"},
		"includeItemsFromAllDrives": {"true"},
	}
	resp, err := apiDo(ctx, tok, http.MethodGet, driveFilesAPI+"?"+params.Encode(), nil, -1, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var r struct {
		Files []driveFile `json:"files"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, fmt.Errorf("respuesta inválida de Drive: %w", err)
	}
	return r.Files, nil
}

func createFolder(ctx context.Context, tok *token, parentID, name string) (string, error) {
	body, err := json.Marshal(map[string]any{"name": name, "mimeType": folderMime, "parents": []string{parentID}})
	if err != nil {
		return "", err
	}
	h := http.Header{}
	h.Set("Content-Type", "application/json; charset=UTF-8")
	resp, err := apiDo(ctx, tok, http.MethodPost, driveFilesAPI+"?supportsAllDrives=true&fields=id",
		bytes.NewReader(body), -1, h)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var f driveFile
	if err := json.NewDecoder(resp.Body).Decode(&f); err != nil {
		return "", fmt.Errorf("respuesta inválida de Drive: %w", err)
	}
	return f.ID, nil
}

// parseFileID acepta un ID de Drive o un enlace del tipo
// https://drive.google.com/file/d/<ID>/view, .../drive/folders/<ID> o ...open?id=<ID>.
func parseFileID(s string) (string, error) {
	s = strings.TrimSpace(s)
	if fileIDRe.MatchString(s) {
		return s, nil
	}
	if u, err := url.Parse(s); err == nil && u.Host != "" {
		if id := u.Query().Get("id"); fileIDRe.MatchString(id) {
			return id, nil
		}
		parts := strings.Split(u.Path, "/")
		for i, p := range parts {
			if (p == "d" || p == "folders") && i+1 < len(parts) && fileIDRe.MatchString(parts[i+1]) {
				return parts[i+1], nil
			}
		}
	}
	return "", fmt.Errorf("no se reconoce un ID ni un enlace de Google Drive en %q", s)
}

func driveGet(ctx context.Context, tok *token, fileID string, params url.Values) (*http.Response, error) {
	params.Set("supportsAllDrives", "true")
	return apiDo(ctx, tok, http.MethodGet, driveFilesAPI+"/"+url.PathEscape(fileID)+"?"+params.Encode(), nil, -1, nil)
}

// apiDo hace una petición autenticada a la API de Drive y convierte las respuestas de
// error en errores legibles. size >= 0 fija Content-Length (necesario con lectores en streaming).
func apiDo(ctx context.Context, tok *token, method, u string, body io.Reader, size int64, header http.Header) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	if size >= 0 {
		req.ContentLength = size
	}
	for k, v := range header {
		req.Header[k] = v
	}
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 == 2 {
		return resp, nil
	}
	defer resp.Body.Close()
	errBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	msg := strings.TrimSpace(string(errBody))
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(errBody, &e) == nil && e.Error.Message != "" {
		msg = e.Error.Message
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("fichero no encontrado o tu cuenta no tiene acceso (%s)", msg)
	}
	return nil, fmt.Errorf("Drive API HTTP %d: %s", resp.StatusCode, msg)
}

func getFileMeta(ctx context.Context, tok *token, fileID string) (*fileMeta, error) {
	resp, err := driveGet(ctx, tok, fileID, url.Values{"fields": {"name,mimeType,size"}})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var m fileMeta
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return nil, fmt.Errorf("respuesta inválida de Drive: %w", err)
	}
	return &m, nil
}

// downloadFile descarga a un fichero temporal en la misma carpeta y lo renombra al
// terminar, para no dejar nunca un fichero a medias con el nombre final.
func downloadFile(ctx context.Context, tok *token, fileID, dest string, size int64) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(dest), "."+filepath.Base(dest)+".*.part")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()

	resp, err := driveGet(ctx, tok, fileID, url.Values{"alt": {"media"}})
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	p := &progress{total: size}
	_, err = io.Copy(tmp, io.TeeReader(resp.Body, p))
	p.finish()
	if err != nil {
		return err
	}
	if size > 0 && p.n != size {
		return fmt.Errorf("descarga incompleta: %d de %d bytes", p.n, size)
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), dest)
}

// sanitizeName convierte el nombre de Drive en un nombre de fichero válido en cualquier SO.
func sanitizeName(name, fallback string) string {
	name = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, name)
	name = strings.TrimRight(strings.TrimSpace(name), ". ")
	if name == "" {
		return fallback
	}
	return name
}

// progress pinta en stderr una barra con porcentaje, bytes, velocidad y tiempo restante.
// Se usa como io.Writer: cada byte escrito cuenta como procesado.
type progress struct {
	total, n int64
	extra    string // texto adicional, p.ej. "12/40 ficheros"
	width    int    // longitud de la última línea pintada
	start    time.Time
	last     time.Time
}

func (p *progress) Write(b []byte) (int, error) {
	if p.start.IsZero() {
		p.start = time.Now()
	}
	p.n += int64(len(b))
	if time.Since(p.last) > 150*time.Millisecond {
		p.print()
		p.last = time.Now()
	}
	return len(b), nil
}

func (p *progress) print() {
	elapsed := time.Since(p.start).Seconds()
	speed := 0.0
	if elapsed > 0 {
		speed = float64(p.n) / elapsed
	}
	var line string
	if p.total > 0 {
		frac := float64(p.n) / float64(p.total)
		if frac > 1 {
			frac = 1
		}
		const width = 25
		filled := int(frac * width)
		bar := strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
		eta := "--"
		if speed > 0 && p.n < p.total {
			eta = formatDuration(time.Duration(float64(p.total-p.n) / speed * float64(time.Second)))
		} else if p.n >= p.total {
			eta = "0s"
		}
		line = fmt.Sprintf("  %s %3.0f%%  %s / %s  %s/s  quedan %s",
			bar, frac*100, humanBytes(p.n), humanBytes(p.total), humanBytes(int64(speed)), eta)
	} else {
		line = fmt.Sprintf("  %s  %s/s", humanBytes(p.n), humanBytes(int64(speed)))
	}
	if p.extra != "" {
		line += "  " + p.extra
	}
	// Rellenar con espacios en vez de usar códigos ANSI, para que funcione también en la consola clásica de Windows.
	n := utf8.RuneCountInString(line)
	pad := ""
	if n < p.width {
		pad = strings.Repeat(" ", p.width-n)
	}
	p.width = n
	fmt.Fprintf(os.Stderr, "\r%s%s", line, pad)
}

func (p *progress) finish() {
	if p.start.IsZero() {
		p.start = time.Now()
	}
	p.print()
	fmt.Fprintf(os.Stderr, "\n  completado en %s\n", formatDuration(time.Since(p.start)))
}

func formatDuration(d time.Duration) string {
	d = d.Round(time.Second)
	h, m, s := int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60
	switch {
	case h > 0:
		return fmt.Sprintf("%dh%02dm", h, m)
	case m > 0:
		return fmt.Sprintf("%dm%02ds", m, s)
	default:
		return fmt.Sprintf("%ds", s)
	}
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
