# Compila binarios estáticos para todas las plataformas en dist\.
# Opcional: define $env:GDRIVE_CLIENT_ID y $env:GDRIVE_CLIENT_SECRET para incrustar el cliente OAuth.
$ErrorActionPreference = 'Stop'
$version = if ($env:VERSION) { $env:VERSION } else { 'dev' }
$ldflags = "-s -w -X main.version=$version -X main.defaultClientID=$env:GDRIVE_CLIENT_ID -X main.defaultClientSecret=$env:GDRIVE_CLIENT_SECRET"
New-Item -ItemType Directory -Force dist | Out-Null
$env:CGO_ENABLED = '0'
foreach ($t in 'windows/amd64','windows/arm64','linux/amd64','linux/arm64','darwin/amd64','darwin/arm64') {
    $os, $arch = $t.Split('/')
    $ext = if ($os -eq 'windows') { '.exe' } else { '' }
    Write-Host "-> $t"
    $env:GOOS = $os; $env:GOARCH = $arch
    go build -trimpath -ldflags $ldflags -o "dist/gdrive-dl-$os-$arch$ext" .
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
}
Remove-Item Env:GOOS, Env:GOARCH
