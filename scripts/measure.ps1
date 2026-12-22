param([Parameter(Mandatory=$true)][int]$HostId,[Parameter(Mandatory=$true)][int]$GuestId)
$ErrorActionPreference = 'Stop'
$LogicalCPUs = [Environment]::ProcessorCount
$AllProcesses = Get-CimInstance Win32_Process
function Get-VibeProcessTree {
    param([int]$RootId)
    $Ids = [Collections.Generic.List[int]]::new()
    $Ids.Add($RootId)
    for ($Index=0; $Index -lt $Ids.Count; $Index++) {
        foreach ($Child in $AllProcesses | Where-Object ParentProcessId -eq $Ids[$Index]) {
            if (-not $Ids.Contains([int]$Child.ProcessId)) { $Ids.Add([int]$Child.ProcessId) }
        }
    }
    return $Ids.ToArray()
}
function Get-VibeSample {
    param([int[]]$Ids)
    $Processes = @($Ids | ForEach-Object { Get-Process -Id $_ -ErrorAction SilentlyContinue })
    [pscustomobject]@{
        CPU = ($Processes | Measure-Object CPU -Sum).Sum
        WorkingSetMiB = [Math]::Round(($Processes | Measure-Object WorkingSet64 -Sum).Sum/1MB,1)
        PrivateMiB = [Math]::Round(($Processes | Measure-Object PrivateMemorySize64 -Sum).Sum/1MB,1)
        Processes = $Processes.Count
    }
}
$HostTree = Get-VibeProcessTree $HostId
$GuestTree = Get-VibeProcessTree $GuestId
$BeforeHost = Get-VibeSample $HostTree
$BeforeGuest = Get-VibeSample $GuestTree
$BeforeHostProcess = Get-VibeSample @($HostId)
$BeforeGuestProcess = Get-VibeSample @($GuestId)
$Watch = [Diagnostics.Stopwatch]::StartNew()
Start-Sleep -Seconds 10
$AfterHost = Get-VibeSample $HostTree
$AfterGuest = Get-VibeSample $GuestTree
$AfterHostProcess = Get-VibeSample @($HostId)
$AfterGuestProcess = Get-VibeSample @($GuestId)
$Seconds = $Watch.Elapsed.TotalSeconds
[pscustomobject]@{
    CPUModel = (Get-CimInstance Win32_Processor | Select-Object -First 1).Name
    LogicalCPUs = $LogicalCPUs
    SystemRAMGiB = [Math]::Round((Get-CimInstance Win32_ComputerSystem).TotalPhysicalMemory/1GB,1)
    SampleSeconds = [Math]::Round($Seconds,2)
    Host = $AfterHost
    Guest = $AfterGuest
    HostProcess = $AfterHostProcess
    GuestProcess = $AfterGuestProcess
    HostProcessCPUPercent = [Math]::Round(100*($AfterHostProcess.CPU-$BeforeHostProcess.CPU)/$Seconds/$LogicalCPUs,3)
    GuestProcessCPUPercent = [Math]::Round(100*($AfterGuestProcess.CPU-$BeforeGuestProcess.CPU)/$Seconds/$LogicalCPUs,3)
    HostCPUPercent = [Math]::Round(100*($AfterHost.CPU-$BeforeHost.CPU)/$Seconds/$LogicalCPUs,3)
    GuestCPUPercent = [Math]::Round(100*($AfterGuest.CPU-$BeforeGuest.CPU)/$Seconds/$LogicalCPUs,3)
    Note = 'One desktop host, one desktop guest and one browser guest. Trees include WebView2 processes. Working-set sums can double-count shared pages. Test builds have loopback debugging enabled. The calling test identifies idle or playing samples.'
} | ConvertTo-Json -Depth 4
