package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const configFileName = "gdrive-dl.yaml"

// fileConfig es el contenido de gdrive-dl.yaml. Ver gdrive-dl.example.yaml.
type fileConfig struct {
	path string // fichero del que se leyó ("" si no hay)

	Credentials  string // ruta a credentials.json
	ClientID     string
	ClientSecret string

	Download struct {
		File      string // ID, enlace o ruta de Drive
		Output    string // carpeta local
		Unzip     bool
		RmZip     bool
		Overwrite bool
	}
	Upload struct {
		File      string // fichero local
		Folder    string // ID, enlace o ruta de carpeta de Drive
		Name      string
		Overwrite bool
	}
}

// localPath resuelve rutas locales del YAML relativas a la carpeta del propio fichero,
// para que la configuración funcione igual se ejecute desde donde se ejecute.
func (c *fileConfig) localPath(p string) string {
	if p == "" || c.path == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(filepath.Dir(c.path), p)
}

// loadFileConfig carga la configuración indicada con -config o, si no, la primera que
// exista de: ./gdrive-dl.yaml, junto al ejecutable, en la carpeta de configuración del usuario.
func loadFileConfig(args []string) (*fileConfig, error) {
	if p := configPathFromArgs(args); p != "" {
		return readFileConfig(p)
	}
	var candidates []string
	candidates = append(candidates, configFileName)
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), configFileName))
	}
	if dir, err := configDir(); err == nil {
		candidates = append(candidates, filepath.Join(dir, configFileName))
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return readFileConfig(p)
		}
	}
	return &fileConfig{}, nil
}

// configPathFromArgs busca -config antes de crear las opciones, porque los valores
// del YAML son los valores por defecto de esas opciones.
func configPathFromArgs(args []string) string {
	for i, a := range args {
		if !strings.HasPrefix(a, "-") {
			continue
		}
		name, val, hasVal := strings.Cut(strings.TrimLeft(a, "-"), "=")
		if name != "config" {
			continue
		}
		if hasVal {
			return val
		}
		if i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func readFileConfig(path string) (*fileConfig, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	values, err := parseSimpleYAML(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c := &fileConfig{path: abs}
	for key, v := range values {
		var err error
		switch key.name {
		case "credentials":
			c.Credentials = v
		case "client_id":
			c.ClientID = v
		case "client_secret":
			c.ClientSecret = v
		case "download.file":
			c.Download.File = v
		case "download.output":
			c.Download.Output = v
		case "download.unzip":
			c.Download.Unzip, err = parseYAMLBool(v)
		case "download.rm_zip":
			c.Download.RmZip, err = parseYAMLBool(v)
		case "download.overwrite":
			c.Download.Overwrite, err = parseYAMLBool(v)
		case "upload.file":
			c.Upload.File = v
		case "upload.folder":
			c.Upload.Folder = v
		case "upload.name":
			c.Upload.Name = v
		case "upload.overwrite":
			c.Upload.Overwrite, err = parseYAMLBool(v)
		default:
			err = errors.New("clave desconocida")
		}
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %s: %w", path, key.line, key.name, err)
		}
	}
	fmt.Fprintln(os.Stderr, "Usando configuración:", abs)
	return c, nil
}

type yamlKey struct {
	name string // "clave" o "seccion.clave"
	line int
}

// parseSimpleYAML lee el subconjunto de YAML que usa la configuración:
//
//	clave: valor          # comentario
//	seccion:
//	  clave: "valor"
//
// Admite valores sin comillas, con comillas dobles (con escapes) o simples, y un nivel de secciones.
func parseSimpleYAML(f *os.File) (map[yamlKey]string, error) {
	out := map[yamlKey]string{}
	seen := map[string]bool{}
	section := ""
	sc := bufio.NewScanner(f)
	for n := 1; sc.Scan(); n++ {
		raw := strings.TrimRight(sc.Text(), " \t\r")
		if n == 1 {
			raw = strings.TrimPrefix(raw, "\ufeff")
		}
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || trimmed == "---" {
			continue
		}
		if strings.HasPrefix(raw, "\t") {
			return nil, fmt.Errorf("línea %d: YAML no admite tabuladores para sangrar, usa espacios", n)
		}
		indented := raw[0] == ' '
		key, rest, ok := strings.Cut(trimmed, ":")
		key = strings.TrimSpace(key)
		if !ok || key == "" || strings.ContainsAny(key, " \"'") {
			return nil, fmt.Errorf("línea %d: se esperaba \"clave: valor\"", n)
		}
		val, err := parseYAMLScalar(rest)
		if err != nil {
			return nil, fmt.Errorf("línea %d: %w", n, err)
		}
		name := key
		switch {
		case !indented && val == "" && strings.TrimSpace(stripComment(rest)) == "":
			section = key // comienzo de sección
			continue
		case !indented:
			section = ""
		case section == "":
			return nil, fmt.Errorf("línea %d: sangría inesperada", n)
		default:
			name = section + "." + key
		}
		if seen[name] {
			return nil, fmt.Errorf("línea %d: clave repetida %q", n, name)
		}
		seen[name] = true
		out[yamlKey{name, n}] = val
	}
	return out, sc.Err()
}

// stripComment quita un comentario " # ..." de un valor sin comillas.
func stripComment(s string) string {
	if strings.HasPrefix(s, "#") {
		return ""
	}
	if i := strings.Index(s, " #"); i >= 0 {
		return s[:i]
	}
	return s
}

func parseYAMLScalar(s string) (string, error) {
	s = strings.TrimSpace(s)
	switch {
	case strings.HasPrefix(s, `"`):
		end := closingQuote(s)
		if end < 0 {
			return "", errors.New("falta cerrar las comillas dobles")
		}
		if rest := strings.TrimSpace(s[end+1:]); rest != "" && !strings.HasPrefix(rest, "#") {
			return "", errors.New("texto inesperado tras las comillas")
		}
		return strconv.Unquote(s[:end+1])
	case strings.HasPrefix(s, "'"):
		for i := 1; i < len(s); i++ {
			if s[i] != '\'' {
				continue
			}
			if i+1 < len(s) && s[i+1] == '\'' { // '' es una comilla escapada
				i++
				continue
			}
			if rest := strings.TrimSpace(s[i+1:]); rest != "" && !strings.HasPrefix(rest, "#") {
				return "", errors.New("texto inesperado tras las comillas")
			}
			return strings.ReplaceAll(s[1:i], "''", "'"), nil
		}
		return "", errors.New("falta cerrar las comillas simples")
	default:
		v := strings.TrimSpace(stripComment(s))
		if v == "~" || v == "null" {
			return "", nil
		}
		return v, nil
	}
}

func closingQuote(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i
		}
	}
	return -1
}

func parseYAMLBool(v string) (bool, error) {
	switch strings.ToLower(v) {
	case "true", "yes", "on", "si", "sí", "":
		return v != "", nil
	case "false", "no", "off":
		return false, nil
	}
	return false, fmt.Errorf("se esperaba true o false, no %q", v)
}
