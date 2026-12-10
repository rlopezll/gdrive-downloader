package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	authEndpoint  = "https://accounts.google.com/o/oauth2/v2/auth"
	tokenEndpoint = "https://oauth2.googleapis.com/token"
	// Solo se pide permiso de escritura cuando se sube algo por primera vez.
	driveReadScope = "https://www.googleapis.com/auth/drive.readonly"
	driveFullScope = "https://www.googleapis.com/auth/drive"
)

// hasScope dice si los permisos concedidos (separados por espacios) cubren el necesario.
func hasScope(granted, need string) bool {
	for _, s := range strings.Fields(granted) {
		if s == need || (s == driveFullScope && need == driveReadScope) {
			return true
		}
	}
	return false
}

// Se pueden incrustar al compilar para que el usuario final no necesite credentials.json:
//
//	go build -ldflags "-X main.defaultClientID=... -X main.defaultClientSecret=..."
//
// En las apps de escritorio el "secret" de Google no es realmente secreto (va dentro del binario);
// la seguridad la da el consentimiento del usuario y PKCE.
var (
	defaultClientID     string
	defaultClientSecret string
)

type clientConfig struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
}

// loadClientConfig busca el cliente OAuth en este orden: -credentials (o "credentials" del YAML),
// client_id del YAML, variables de entorno, credentials.json junto al ejecutable,
// credentials.json en la carpeta de configuración, y por último los valores incrustados al compilar.
func loadClientConfig(path, clientID, clientSecret string) (clientConfig, error) {
	if path != "" {
		return readCredentialsFile(path)
	}
	if clientID != "" {
		return clientConfig{ClientID: clientID, ClientSecret: clientSecret}, nil
	}
	if id := os.Getenv("GDRIVE_CLIENT_ID"); id != "" {
		return clientConfig{ClientID: id, ClientSecret: os.Getenv("GDRIVE_CLIENT_SECRET")}, nil
	}
	for _, p := range candidateCredentialPaths() {
		if _, err := os.Stat(p); err == nil {
			return readCredentialsFile(p)
		}
	}
	if defaultClientID != "" {
		return clientConfig{ClientID: defaultClientID, ClientSecret: defaultClientSecret}, nil
	}
	return clientConfig{}, errors.New("no hay cliente OAuth configurado: pon credentials.json junto al ejecutable, " +
		"usa -credentials, o define GDRIVE_CLIENT_ID / GDRIVE_CLIENT_SECRET (ver README)")
}

func candidateCredentialPaths() []string {
	var ps []string
	if exe, err := os.Executable(); err == nil {
		ps = append(ps, filepath.Join(filepath.Dir(exe), "credentials.json"))
	}
	if dir, err := configDir(); err == nil {
		ps = append(ps, filepath.Join(dir, "credentials.json"))
	}
	return ps
}

// readCredentialsFile lee el JSON que descarga la consola de Google Cloud.
func readCredentialsFile(path string) (clientConfig, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return clientConfig{}, fmt.Errorf("no se encuentra el fichero de credenciales OAuth %s (descárgalo de Google Cloud, ver README)", path)
	}
	if err != nil {
		return clientConfig{}, err
	}
	var f struct {
		Installed *clientConfig `json:"installed"`
		Web       *clientConfig `json:"web"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		return clientConfig{}, fmt.Errorf("%s: %w", path, err)
	}
	c := f.Installed
	if c == nil {
		c = f.Web
	}
	if c == nil || c.ClientID == "" {
		return clientConfig{}, fmt.Errorf("%s no contiene un cliente OAuth de escritorio (\"installed\")", path)
	}
	return *c, nil
}

func configDir() (string, error) {
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "gdrive-downloader"), nil
}

type token struct {
	ClientID     string    `json:"client_id"`
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token"`
	Scope        string    `json:"scope"`
	Expiry       time.Time `json:"expiry"`
}

func tokenPath() (string, error) {
	d, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "token.json"), nil
}

func loadToken(clientID string) *token {
	p, err := tokenPath()
	if err != nil {
		return nil
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	var t token
	if json.Unmarshal(data, &t) != nil || t.ClientID != clientID {
		return nil
	}
	return &t
}

func saveToken(t *token) error {
	p, err := tokenPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o600)
}

func deleteToken() error {
	p, err := tokenPath()
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// getToken devuelve un access token válido con el permiso scope: el guardado, uno renovado,
// o uno nuevo pidiendo permiso al usuario en el navegador.
func getToken(ctx context.Context, cfg clientConfig, scope string) (*token, error) {
	t := loadToken(cfg.ClientID)
	if t != nil && !hasScope(t.Scope, scope) {
		fmt.Fprintln(os.Stderr, "  Hace falta un permiso adicional de Google Drive para esta operación.")
		t = nil
	}
	if t != nil && t.AccessToken != "" && time.Until(t.Expiry) > time.Minute {
		return t, nil
	}
	var err error
	if t != nil && t.RefreshToken != "" {
		var nt *token
		if nt, err = refreshToken(ctx, cfg, t.RefreshToken); err == nil {
			storeToken(nt)
			return nt, nil
		}
		fmt.Fprintln(os.Stderr, "No se pudo renovar la sesión, hay que volver a autorizar:", err)
	}
	if t, err = browserLogin(ctx, cfg, scope); err != nil {
		return nil, err
	}
	storeToken(t)
	return t, nil
}

func storeToken(t *token) {
	if err := saveToken(t); err != nil {
		fmt.Fprintln(os.Stderr, "Aviso: no se pudo guardar la sesión:", err)
	}
}

func refreshToken(ctx context.Context, cfg clientConfig, refresh string) (*token, error) {
	t, err := postToken(ctx, cfg, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refresh},
	})
	if err != nil {
		return nil, err
	}
	if t.RefreshToken == "" {
		t.RefreshToken = refresh
	}
	return t, nil
}

func postToken(ctx context.Context, cfg clientConfig, form url.Values) (*token, error) {
	form.Set("client_id", cfg.ClientID)
	if cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var r struct {
		AccessToken      string `json:"access_token"`
		ExpiresIn        int    `json:"expires_in"`
		RefreshToken     string `json:"refresh_token"`
		Scope            string `json:"scope"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, fmt.Errorf("respuesta inválida del servidor de tokens (HTTP %d): %w", resp.StatusCode, err)
	}
	if r.Error != "" || r.AccessToken == "" {
		return nil, fmt.Errorf("error de autenticación: %s %s", r.Error, r.ErrorDescription)
	}
	return &token{
		ClientID:     cfg.ClientID,
		AccessToken:  r.AccessToken,
		RefreshToken: r.RefreshToken,
		Scope:        r.Scope,
		Expiry:       time.Now().Add(time.Duration(r.ExpiresIn) * time.Second),
	}, nil
}

// browserLogin hace el flujo OAuth de "aplicación instalada": abre el navegador con la
// pantalla de consentimiento de Google y recibe el código en un servidor local de un solo uso.
func browserLogin(ctx context.Context, cfg clientConfig, scope string) (*token, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("no se pudo abrir el puerto local para el login: %w", err)
	}
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d/", ln.Addr().(*net.TCPAddr).Port)

	verifier := randomString()
	sum := sha256.Sum256([]byte(verifier))
	state := randomString()

	authURL := authEndpoint + "?" + url.Values{
		"client_id":              {cfg.ClientID},
		"redirect_uri":           {redirectURI},
		"response_type":          {"code"},
		"scope":                  {scope},
		"include_granted_scopes": {"true"},
		"code_challenge":         {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method":  {"S256"},
		"state":                  {state},
		"access_type":            {"offline"}, // para obtener refresh token
		"prompt":                 {"consent"},
	}.Encode()

	type result struct {
		code string
		err  error
	}
	ch := make(chan result, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("state") == "" && q.Get("error") == "" {
			http.NotFound(w, r) // p.ej. /favicon.ico
			return
		}
		var res result
		switch {
		case q.Get("error") != "":
			res.err = fmt.Errorf("autorización denegada: %s", q.Get("error"))
		case q.Get("state") != state:
			res.err = errors.New("respuesta de autorización no válida (state no coincide)")
		default:
			res.code = q.Get("code")
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		msg := "Autorizado. Ya puedes cerrar esta pestaña y volver a la terminal."
		if res.err != nil {
			msg = "Error: " + res.err.Error()
		}
		fmt.Fprintf(w, `<!DOCTYPE html><meta charset="utf-8"><title>gdrive-dl</title>`+
			`<body style="font-family:sans-serif;padding:3em"><h2>%s</h2></body>`, html.EscapeString(msg))
		select {
		case ch <- res:
		default:
		}
	})}
	go srv.Serve(ln)
	defer srv.Close()

	fmt.Fprintln(os.Stderr, "Abriendo el navegador para autorizar el acceso a Google Drive...")
	fmt.Fprintln(os.Stderr, "Si no se abre, visita esta URL:\n\n"+authURL+"\n")
	openBrowser(authURL)

	var res result
	select {
	case res = <-ch:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(5 * time.Minute):
		return nil, errors.New("tiempo de espera agotado esperando la autorización")
	}
	if res.err != nil {
		return nil, res.err
	}
	return postToken(ctx, cfg, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {res.code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {verifier},
	})
}

func randomString() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func openBrowser(u string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	case "darwin":
		cmd = exec.Command("open", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	_ = cmd.Start() // si falla, el usuario tiene la URL impresa
}
