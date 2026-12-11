$executable = Join-Path $PSScriptRoot 'package-install.exe'
if (-not (Test-Path -LiteralPath $executable -PathType Leaf)) {
    throw 'Keep enable.ps1 next to package-install.exe.'
}
$installFunction = {
    & $executable @args
}.GetNewClosure()
Set-Item -Path Function:global:install -Value $installFunction
