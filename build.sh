#!/bin/sh
# Compila binarios estáticos para todas las plataformas en dist/.
# Opcional: exporta GDRIVE_CLIENT_ID y GDRIVE_CLIENT_SECRET para incrustar el cliente OAuth
# en el binario (así el usuario final no necesita credentials.json).
set -eu
VERSION=${VERSION:-$(git describe --tags --always 2>/dev/null || echo dev)}
LDFLAGS="-s -w -X main.version=$VERSION -X main.defaultClientID=${GDRIVE_CLIENT_ID:-} -X main.defaultClientSecret=${GDRIVE_CLIENT_SECRET:-}"
mkdir -p dist
for target in windows/amd64 windows/arm64 linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
  os=${target%/*}; arch=${target#*/}
  ext=""; [ "$os" = windows ] && ext=.exe
  echo "-> $os/$arch"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "$LDFLAGS" -o "dist/gdrive-dl-$os-$arch$ext" .
done
