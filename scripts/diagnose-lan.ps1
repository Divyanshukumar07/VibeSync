param([ValidateRange(1, 65535)][int]$Port = 8787, [switch]$ConsoleServer)
$ErrorActionPreference = 'Stop'
$ProjectRoot = Split-Path -Parent $PSScriptRoot
$Binary = Join-Path $ProjectRoot $(if ($ConsoleServer) { 'bin\vibesync-server.exe' } else { 'bin\VibeSync.exe' })

Write-Host 'This diagnostic reads local settings and probes only localhost. It does not change firewall rules.'
try {
    $Response = Invoke-WebRequest -UseBasicParsing -Uri "http://localhost:$Port/api/health" -TimeoutSec 5 -MaximumRedirection 0
    $Health = $Response.Content | ConvertFrom-Json
    if ($Health.service -ne 'VibeSync' -or $Health.status -ne 'ok') { throw 'Unexpected health response' }
    Write-Host 'Local HTTP API reachable.'
} catch {
    Write-Warning "Local API check failed. Start VibeSync or verify the port. $($_.Exception.Message)"
}
try {
    Get-NetTCPConnection -State Listen -LocalPort $Port -ErrorAction Stop |
        Select-Object LocalAddress, LocalPort, OwningProcess | Format-Table -AutoSize
} catch {
    Write-Warning "No listener could be inspected on port $Port. The server may be stopped."
}
try {
    Get-NetConnectionProfile -ErrorAction Stop |
        Select-Object InterfaceAlias, NetworkCategory, IPv4Connectivity | Format-Table -AutoSize
    Get-NetIPAddress -AddressFamily IPv4 -ErrorAction Stop |
        Where-Object AddressState -eq 'Preferred' |
        Select-Object InterfaceAlias, IPAddress | Format-Table -AutoSize
    Get-NetFirewallProfile -PolicyStore ActiveStore -ErrorAction Stop |
        Select-Object Name, Enabled, DefaultInboundAction | Format-Table -AutoSize
    $Rules = @(Get-NetFirewallApplicationFilter -PolicyStore ActiveStore -ErrorAction Stop |
        Where-Object Program -eq $Binary | Get-NetFirewallRule -ErrorAction Stop)
    if ($Rules.Count) {
        $Rules | Select-Object DisplayName, Enabled, Direction, Action, Profile | Format-Table -AutoSize
        $Rules | Get-NetFirewallPortFilter | Select-Object Protocol, LocalPort | Format-Table -AutoSize
        $Rules | Get-NetFirewallAddressFilter | Select-Object RemoteAddress | Format-Table -AutoSize
    } else {
        Write-Host 'No explicit firewall rule matched the current executable. Other rules or policy may apply.'
    }
} catch {
    Write-Warning "Network or firewall inspection was unavailable. $($_.Exception.Message)"
}
Write-Host "Open the selected guest address with /diagnostics.html on the second device."
Write-Host 'A host-side result cannot verify guest routing, hotspot isolation or effective inbound firewall access.'
