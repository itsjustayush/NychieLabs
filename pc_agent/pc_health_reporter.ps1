<#
.SYNOPSIS
  NychieLabs PC Real-Time Health Telemetry Webhook Reporter.
  Runs on logon/boot, maintains ADB port-forward (8080), and pushes laptop CPU/RAM/Disk/Battery/Uptime to NychieLabs.
#>

param(
    [int]$IntervalSec = 10,
    [string]$Endpoint = "http://127.0.0.1:8080/api/pc/telemetry"
)

$adb = "D:\AndroidCoding\platform-tools\adb.exe"
$token = $env:NYCHIE_API_TOKEN

function Resolve-TabletToken {
    if ($script:token) { return $script:token }
    if (!(Test-Path $adb)) { return "" }
    try {
        $raw = & $adb shell "run-as com.termux /data/data/com.termux/files/usr/bin/cat /data/data/com.termux/files/home/nychie/config/server.env" 2>$null
        foreach ($line in ($raw -split "`r?`n")) {
            if ($line -match "^NYCHIE_API_TOKEN=(.+)$") {
                $script:token = $matches[1].Trim()
                return $script:token
            }
        }
    } catch {}
    return ""
}

while ($true) {
    try {
        if (Test-Path $adb) {
            & $adb forward tcp:8080 tcp:8080 2>$null | Out-Null
        }
        $tok = Resolve-TabletToken
        if ($tok) {
            $os = Get-CimInstance Win32_OperatingSystem
            $cpu = (Get-CimInstance Win32_Processor | Measure-Object -Property LoadPercentage -Average).Average
            $ramTotalMb = [math]::Round($os.TotalVisibleMemorySize / 1024)
            $ramFreeMb = [math]::Round($os.FreePhysicalMemory / 1024)
            $ramUsedMb = $ramTotalMb - $ramFreeMb
            $uptimeSec = [int64]((Get-Date) - $os.LastBootUpTime).TotalSeconds
            $cDrive = Get-PSDrive C -ErrorAction SilentlyContinue
            $eDrive = Get-PSDrive E -ErrorAction SilentlyContinue
            $bat = Get-CimInstance Win32_Battery -ErrorAction SilentlyContinue | Select-Object -First 1

            $payload = @{
                hostname       = $env:COMPUTERNAME
                cpu_pct        = [math]::Round([double]$cpu, 1)
                ram_used_mb    = $ramUsedMb
                ram_total_mb   = $ramTotalMb
                disk_c_free_gb = if ($cDrive) { [math]::Round($cDrive.Free / 1GB, 1) } else { 0 }
                disk_e_free_gb = if ($eDrive) { [math]::Round($eDrive.Free / 1GB, 1) } else { 0 }
                battery_pct    = if ($bat) { [int]$bat.EstimatedChargeRemaining } else { 100 }
                uptime_sec     = $uptimeSec
            } | ConvertTo-Json

            Invoke-RestMethod -Uri $Endpoint -Method Post -Headers @{
                Authorization  = "Bearer $tok"
                "Content-Type" = "application/json"
            } -Body $payload -TimeoutSec 4 | Out-Null
        }
    } catch {}
    Start-Sleep -Seconds $IntervalSec
}
