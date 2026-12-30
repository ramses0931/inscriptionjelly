# Fabrique le paquet à donner à une autre personne : programme pour Intel/AMD et ARM, avec le mode d'emploi.
param([string]$Go = 'go')
$ErrorActionPreference = 'Stop'; Set-Location $PSScriptRoot
$v = [regex]::Match([IO.File]::ReadAllText("$PSScriptRoot\main.go"), 'const version = "([\d.]+)"').Groups[1].Value
$t = Join-Path $env:TEMP "partage-$PID"; $d = "$t\inscriptionjelly"; New-Item -ItemType Directory -Force "$d\data" | Out-Null
$utf = New-Object Text.UTF8Encoding $false

foreach ($a in 'amd64', 'arm64') {
  $env:GOOS = 'linux'; $env:GOARCH = $a; $env:CGO_ENABLED = '0'
  & $Go build -trimpath -ldflags '-s -w' -o "$t\p-$a" .; if ($LASTEXITCODE) { throw 'compilation' }
  $env:GOOS = ''; $env:GOARCH = ''
  & $Go run ./outils/archive "$t\p-$a" "$d\programme-$a.tar.gz"; if ($LASTEXITCODE) { throw 'archive' }
}
foreach ($f in 'Dockerfile', '.dockerignore', 'docker-compose.yml') { [IO.File]::WriteAllText("$d\$f", [IO.File]::ReadAllText("$PSScriptRoot\partage\$f").Replace("`r", '').Replace('VERSION', $v), $utf) }
# Avec BOM et fins de ligne Windows : lisible dans tous les éditeurs
[IO.File]::WriteAllText("$d\LISEZMOI.txt", [IO.File]::ReadAllText("$PSScriptRoot\partage\LISEZMOI.txt").Replace("`r", '').Replace('VERSION', $v).Replace("`n", "`r`n"), (New-Object Text.UTF8Encoding $true))
# Licences des bibliothèques contenues dans le programme
$env:GOOS = 'linux'; $l = New-Object Text.StringBuilder
[void]$l.Append("Ce programme s'inspire de jfa-go, de Harvey Tindall (licence MIT).`nIl contient les bibliothèques suivantes.`n")
$m = @(& $Go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}|{{.Dir}}{{end}}{{end}}' .) | Where-Object { $_ } | Sort-Object -Unique
$env:GOOS = ''
foreach ($x in @("Go|$(& $Go env GOROOT)") + $m) {
  $n, $dir = $x -split '\|', 2; $q = Get-ChildItem -LiteralPath $dir -File | Where-Object { $_.Name -match '^(LICEN[CS]E|COPYING|NOTICE)' }
  if (-not $q) { throw "licence introuvable : $n" }
  [void]$l.Append("`n`n======== $n ========`n"); foreach ($y in $q) { [void]$l.Append([IO.File]::ReadAllText($y.FullName) + "`n") }
}
[IO.File]::WriteAllText("$d\LICENCES.txt", $l.ToString(), $utf)
$out = Join-Path $PSScriptRoot "..\inscriptionjelly-$v-synology.zip"
& $Go run ./outils/paquet $d $out; if ($LASTEXITCODE) { throw 'paquet' }
Remove-Item -Recurse -Force $t
"Paquet : $((Resolve-Path $out).Path)"
