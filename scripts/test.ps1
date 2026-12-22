param([switch]$Race)
. "$PSScriptRoot\toolchain.ps1"

Invoke-VibeBuildStep $Go @('-C', $Backend, 'vet', './...')
$Options = @('-C', $Backend, 'test', '-count=1', '-cover')
$OriginalCC = $env:CC
$OriginalCgo = $env:CGO_ENABLED
if ($Race) {
    # Allow a process-local LLVM-MinGW compiler on PCs with 32-bit system GCC.
    $Compiler = Join-Path $Root '.tools\llvm-mingw-20261215-ucrt-x86_64\bin\x86_64-w64-mingw32-clang.exe'
    if (-not $env:CC -and (Test-Path -LiteralPath $Compiler)) {
        $env:CC = '"' + $Compiler + '"'
    }
    $env:CGO_ENABLED = '1'
    $Options += '-race'
}
try {
    Invoke-VibeBuildStep $Go ($Options + './...')
} finally {
    $env:CC = $OriginalCC
    $env:CGO_ENABLED = $OriginalCgo
}
