# gdrive-dl

Descarga ficheros de Google Drive, opcionalmente descomprimiéndolos si son `.zip`, y sube
ficheros a Drive sobrescribiendo los que ya existan.

- Un único ejecutable por plataforma (Windows, Linux, macOS; x64 y ARM), sin nada que instalar.
- Escrito en Go usando solo la librería estándar: no tiene dependencias externas.
- Pide permiso en el navegador con OAuth de Google y guarda la sesión. Para descargar pide solo
  lectura; el permiso de escritura se pide la primera vez que se sube algo.
- Muestra en qué paso va (`[2/3] ...`) y una barra de progreso con velocidad y tiempo restante.
- Se configura con un fichero YAML (`gdrive-dl.yaml`) o con opciones en la línea de comandos.

## Uso

```
gdrive-dl [download] [opciones] [ID, enlace o ruta de Drive]
gdrive-dl upload [opciones] [fichero local]
```

Para indicar un fichero o una carpeta de Drive vale cualquiera de estas formas:

- Una **ruta** dentro de *Mi unidad*: `/Proyectos/Backups/datos.zip`.
- Un **enlace**: `https://drive.google.com/file/d/…/view` o `https://drive.google.com/drive/folders/…`.
- Un **ID**: `1AbCdEf…`.

### Descargar

| Opción | Qué hace |
|---|---|
| `-o DIR` | Carpeta de destino (por defecto, la actual). |
| `-unzip` | Descomprime el fichero en `DIR/<nombre-sin-.zip>/`. |
| `-rm-zip` | Borra el `.zip` tras descomprimirlo (requiere `-unzip`). |
| `-y` / `-force` | Sobrescribe sin preguntar. Sin esta opción, pregunta si el fichero o la carpeta ya existen. |
| `-logout` | Borra la sesión guardada. |

```
gdrive-dl https://drive.google.com/file/d/1AbCdEf.../view
gdrive-dl -unzip -o ./datos /Proyectos/Backups/datos.zip
gdrive-dl -unzip -rm-zip -y 1AbCdEf...
```

### Subir

| Opción | Qué hace |
|---|---|
| `-folder X` | Carpeta de Drive destino: ruta, enlace o ID. Por defecto, la raíz de *Mi unidad*. Las carpetas de la ruta que no existan se crean. |
| `-name N` | Nombre en Drive (por defecto, el del fichero local). |
| `-y` / `-force` | Si ya existe un fichero con ese nombre en la carpeta, lo sobrescribe sin preguntar. |

```
gdrive-dl upload informe.zip
gdrive-dl upload -folder /Proyectos/Backups -y informe.zip
```

Al sobrescribir se reemplaza el contenido del fichero existente, no se crea uno nuevo, así que
conserva el mismo ID, enlace y permisos de compartición, y Drive guarda la versión anterior en
su historial de versiones.

### Opciones comunes

| Opción | Qué hace |
|---|---|
| `-config F` | Fichero de configuración YAML. |
| `-credentials F` | Ruta al `credentials.json` del cliente OAuth. |

## Fichero de configuración

Copia [`gdrive-dl.example.yaml`](gdrive-dl.example.yaml) como `gdrive-dl.yaml` y ajústalo:

```yaml
credentials: credentials.json

download:
  file: /Proyectos/Backups/datos.zip
  output: ./descargas
  unzip: true
  overwrite: false

upload:
  folder: /Proyectos/Backups
  overwrite: true
```

Con esto basta con ejecutar `gdrive-dl` o `gdrive-dl upload datos.zip`.

- **Dónde se busca:** la ruta de `-config`, `./gdrive-dl.yaml`, junto al ejecutable, y en la
  carpeta de configuración del usuario.
- **Prioridad:** las opciones de la línea de comandos mandan sobre el fichero.
- **Rutas locales relativas:** se resuelven desde la carpeta del propio YAML.
- **Formato:** se lee un subconjunto de YAML, que es suficiente para este fichero: claves,
  secciones de un nivel, comentarios `#` y valores con o sin comillas. Las claves desconocidas
  dan error, para detectar erratas.

La sesión se guarda en `%AppData%\gdrive-downloader\token.json` (Windows),
`~/.config/gdrive-downloader/` (Linux) o `~/Library/Application Support/gdrive-downloader/` (macOS).

## Configuración en Google Cloud (una sola vez)

1. Entra en <https://console.cloud.google.com/> y crea un proyecto.
2. En **APIs y servicios → Biblioteca**, activa la **Google Drive API**.
3. En **Pantalla de consentimiento OAuth**, elige el tipo *Externo*, rellena el nombre de la app
   y añade los permisos `.../auth/drive.readonly` y `.../auth/drive`. Mientras la app esté en
   modo *Prueba*, añade como *usuarios de prueba* las cuentas que la vayan a usar.
4. En **Credenciales → Crear credenciales → ID de cliente de OAuth**, elige el tipo
   **Aplicación de escritorio** y descarga el JSON.
5. Haz una de estas tres cosas:
   - Guarda el JSON como `credentials.json` y apúntalo en el YAML con `credentials:`.
   - Copia `client_id` y `client_secret` en el YAML.
   - Incrústalos al compilar (ver abajo), y así el ejecutable funciona solo.

## Compilar

Hace falta Go 1.22 o posterior (<https://go.dev/dl/>, o `winget install GoLang.Go`).

```sh
go build -o gdrive-dl .            # solo para tu máquina
./build.sh                          # todas las plataformas -> dist/   (o .\build.ps1 en Windows)
```

Para incrustar el cliente OAuth y distribuir un único fichero:

```sh
GDRIVE_CLIENT_ID=xxx.apps.googleusercontent.com GDRIVE_CLIENT_SECRET=yyy ./build.sh
```

En las aplicaciones de escritorio el "client secret" no es realmente secreto (Google lo sabe
y lo trata así). Lo que protege la cuenta es que cada usuario da su consentimiento, junto con PKCE.

## Limitaciones

- **Modo Prueba:** mientras la pantalla de consentimiento esté en modo *Prueba*, solo pueden
  usar la app los usuarios de prueba, y la sesión caduca a los 7 días (se vuelve a pedir permiso).
  Para uso abierto hay que publicar la app, y `drive` y `drive.readonly` son permisos
  *restringidos*, así que Google exige verificar la app.
- **Rutas:** las rutas se resuelven dentro de *Mi unidad*. Para unidades compartidas usa un
  enlace o un ID.
- **Documentos de Google:** los Docs, Sheets y Slides nativos no se pueden descargar tal cual;
  solo los ficheros subidos (zip, pdf, etc.).
- **Máquinas sin navegador:** el login necesita un navegador en la misma máquina, porque la
  redirección va a `127.0.0.1`.
- **macOS:** el binario no está firmado. La primera vez hay que abrirlo con clic derecho →
  Abrir, o ejecutar `xattr -d com.apple.quarantine gdrive-dl`.
