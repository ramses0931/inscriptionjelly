# Met en ligne sur Docker Hub la version du paquet déjà fabriqué par partager.ps1. Le jeton est demandé à l'écran la première fois, puis gardé chiffré sur ce PC.
param([string]$Go = 'go', [string]$Image = 'ramses0931/inscriptionjelly', [string]$Journal = "$env:TEMP\publier.txt")
$ErrorActionPreference = 'Stop'; Set-Location $PSScriptRoot
$Host.UI.RawUI.WindowTitle = 'Publication de inscriptionjelly'
$v = [regex]::Match([IO.File]::ReadAllText("$PSScriptRoot\main.go"), 'const version = "([\d.]+)"').Groups[1].Value
$zip = (Resolve-Path "..\inscriptionjelly-$v-synology.zip").Path
$exe = Join-Path $env:TEMP "publier-$PID.exe"
& $Go build -o $exe ./outils/publier; if ($LASTEXITCODE) { throw 'compilation' }
[Console]::OutputEncoding = [Text.Encoding]::UTF8
Write-Host "`n  Mise en ligne de $Image, version $v`n" -ForegroundColor Cyan
# Jeton gardé pour les fois suivantes, chiffré par Windows : seule cette session Windows, sur ce PC, peut le relire.
$garde = Join-Path $env:APPDATA 'inscriptionjelly\docker-hub.txt'
$s = $null
if (Test-Path $garde) { try { $s = [IO.File]::ReadAllText($garde).Trim() | ConvertTo-SecureString } catch { $s = $null } }
$connu = $null -ne $s
if ($connu) { Write-Host '  Jeton enregistré trouvé : rien à coller.' }
else {
  Write-Host '  Colle ici le jeton Docker Hub (clic droit ou Ctrl+V), puis appuie sur Entrée.'
  Write-Host '  Il reste caché, puis il est gardé chiffré sur ce PC pour les prochaines fois.'
  $s = Read-Host '  Jeton' -AsSecureString
}
$p = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($s)
try { [Runtime.InteropServices.Marshal]::PtrToStringBSTR($p) | & $exe $zip $Image $v partage\en-ligne\presentation.md partage\en-ligne\docker-compose.yml | Tee-Object -FilePath $Journal; $ok = $LASTEXITCODE -eq 0 } finally { [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($p); Remove-Item $exe -ErrorAction SilentlyContinue }
if ($ok -and -not $connu) {
  New-Item -ItemType Directory -Force (Split-Path $garde) | Out-Null
  [IO.File]::WriteAllText($garde, ($s | ConvertFrom-SecureString)); 'Jeton enregistré, chiffré.' | Tee-Object -FilePath $Journal -Append
}
if (-not $ok -and $connu) { Write-Host "`n  Si Docker Hub refuse le jeton, supprime $garde et recommence." }
if (-not $connu) { Read-Host "`n  Appuie sur Entrée pour fermer" }