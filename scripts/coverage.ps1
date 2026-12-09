# Measures the test coverage of the whole module (PowerShell version of
# scripts/coverage.sh, same steps and outputs).
#
#   scripts\coverage.ps1 [extra go test flags, e.g. -run TestX -timeout 15m]
#
# Produces coverage.out and coverage.html in the repository root and prints the
# coverage per package and in total.
#
# When $env:COVERAGE_MIN is set (a percentage, e.g. 80) and the total coverage
# is below it, the script prints "coverage X% is below minimum Y%" and exits 1
# after all the outputs above have been written.
$ErrorActionPreference = 'Stop'
Set-Location (Join-Path $PSScriptRoot '..')
$root = (Get-Location).Path

foreach ($p in '.cover', 'coverage.out', 'coverage.html') {
    if (Test-Path $p) { Remove-Item -Recurse -Force $p }
}
New-Item -ItemType Directory -Force (Join-Path $root '.cover/cmd') | Out-Null
$env:FREESSHD_COVERDIR = Join-Path $root '.cover/cmd'

# -count=1: never use cached test results. With -coverpkg=./... a cached
# result replays a profile recorded against older sources, whose stale blocks
# (count 0) then lower the coverage of the packages that changed since.
& go test ./... '-count=1' '-coverpkg=./...' '-covermode=atomic' '-coverprofile=.cover/unit.out' @args
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

# No data (e.g. -short skips the CLI tests) is not an error.
$ErrorActionPreference = 'Continue'
& go tool covdata textfmt '-i=.cover/cmd' '-o=.cover/cmd.out' 2>$null | Out-Null
$ErrorActionPreference = 'Stop'

# Merge: the mode line of unit.out, then the blocks of cmd.out without its mode
# line. go tool cover adds up the counts of repeated blocks.
$lines = [System.Collections.Generic.List[string]]::new()
$lines.AddRange([string[]](Get-Content '.cover/unit.out'))
if ((Test-Path '.cover/cmd.out') -and (Get-Item '.cover/cmd.out').Length -gt 0) {
    $lines.AddRange([string[]](Get-Content '.cover/cmd.out' | Select-Object -Skip 1))
}
[System.IO.File]::WriteAllText((Join-Path $root 'coverage.out'), (($lines -join "`n") + "`n"))

& go tool cover '-html=coverage.out' -o coverage.html
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

# Per package: a block is covered when any of its (repeated) lines has a count > 0.
$stmts = @{}; $hit = @{}
foreach ($l in ($lines | Select-Object -Skip 1)) {
    $f = $l -split ' '
    if ($f.Count -ne 3) { continue }
    $stmts[$f[0]] = [int]$f[1]
    if ([long]$f[2] -gt 0) { $hit[$f[0]] = $true }
}
$tot = @{}; $cov = @{}
foreach ($k in $stmts.Keys) {
    $file = ($k -split ':')[0]
    $pkg = $file.Substring(0, $file.LastIndexOf('/'))
    $tot[$pkg] += $stmts[$k]
    if ($hit.ContainsKey($k)) { $cov[$pkg] += $stmts[$k] }
}
Write-Output 'coverage per package:'
foreach ($p in ($tot.Keys | Sort-Object)) {
    $pct = if ($tot[$p]) { 100.0 * $cov[$p] / $tot[$p] } else { 0 }
    Write-Output ('  {0,-50} {1,5:N1}%' -f $p, $pct)
}

$func = & go tool cover '-func=coverage.out'
if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
$total = $func | Select-Object -Last 1
$total

if ($env:COVERAGE_MIN) {
    $inv = [System.Globalization.CultureInfo]::InvariantCulture
    $pctText = (($total -split '\s+')[-1]).TrimEnd('%')
    $pct = [double]::Parse($pctText, $inv)
    $min = [double]::Parse($env:COVERAGE_MIN, $inv)
    if ($pct -lt $min) {
        [Console]::Error.WriteLine("coverage $pctText% is below minimum $($env:COVERAGE_MIN)%")
        exit 1
    }
    Write-Output "coverage $pctText% meets minimum $($env:COVERAGE_MIN)%"
}
