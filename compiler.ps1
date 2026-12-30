# Compile le programme pour le NAS et fabrique programme.tar.gz. Il faut Go 1.27 ou plus récent.
param([string]$Go = 'go')
$ErrorActionPreference = 'Stop'; Set-Location $PSScriptRoot
$sortie = Join-Path $env:TEMP 'inscriptions-linux'
$env:GOOS = 'linux'; $env:GOARCH = 'amd64'; $env:CGO_ENABLED = '0'
& $Go build -trimpath -ldflags '-s -w' -o $sortie .; if ($LASTEXITCODE) { throw 'compilation' }
$env:GOOS = ''; $env:GOARCH = ''
& $Go run ./outils/archive $sortie (Join-Path $PSScriptRoot '..\programme.tar.gz'); if ($LASTEXITCODE) { throw 'archive' }
Remove-Item $sortie
