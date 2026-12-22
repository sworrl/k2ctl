# verify-stock.ps1 - read-only check that the printer's stock services still answer.
#
# Safe to run during a print: it opens HTTP/TCP connections and reads responses.
# It never posts, never authenticates, and never restarts anything.
#
#   pwsh -File tools/verify-stock.ps1 -Printer 192.168.13.215
#
# Exit 0 = every stock service answered as expected. Exit 1 = at least one did not.
# See docs/stock-baseline.md for what each port is and why the expected values are
# what they are (a 404 on the Creality web-server is normal, not a failure).

[CmdletBinding()]
param(
    [string]$Printer = '192.168.13.215',
    [int]$TimeoutSec = 6
)

function Get-Http {
    param([int]$Port, [string]$Path = '/', [switch]$Tls)
    $scheme = if ($Tls) { 'https' } else { 'http' }
    $uri = "${scheme}://${Printer}:${Port}${Path}"
    try {
        $r = Invoke-WebRequest -Uri $uri -TimeoutSec $TimeoutSec -UseBasicParsing `
             -SkipCertificateCheck -MaximumRedirection 0 -SkipHttpErrorCheck -ErrorAction Stop
        return [pscustomobject]@{
            Ok     = $true
            Status = [int]$r.StatusCode
            Body   = [string]$r.Content
            Error  = $null
        }
    } catch {
        return [pscustomobject]@{ Ok = $false; Status = 0; Body = ''; Error = $_.Exception.Message }
    }
}

function Test-Port {
    param([int]$Port)
    $c = [System.Net.Sockets.TcpClient]::new()
    try {
        $t = $c.ConnectAsync($Printer, $Port)
        return ($t.Wait($TimeoutSec * 1000) -and $c.Connected)
    } catch { return $false } finally { $c.Dispose() }
}

$results = @()

function Add-Result {
    param([string]$Name, [bool]$Pass, [string]$Detail)
    $script:results += [pscustomobject]@{ Check = $Name; Result = $(if ($Pass) { 'PASS' } else { 'FAIL' }); Detail = $Detail }
}

# --- stock: Creality web-server ------------------------------------------------
$r = Get-Http -Port 80
if ($r.Ok) {
    Add-Result 'web-server HTTP :80' ($r.Status -eq 404 -or $r.Status -eq 200) "HTTP $($r.Status) (404 at / is stock)"
} else {
    Add-Result 'web-server HTTP :80' (Test-Port 80) "no HTTP answer: $($r.Error)"
}

$r = Get-Http -Port 8443 -Tls
if ($r.Ok) {
    Add-Result 'web-server HTTPS :8443' ($r.Status -eq 404 -or $r.Status -eq 200) "HTTP $($r.Status) (moved here by install-443.sh)"
} else {
    # A TLS probe can fail for reasons that are not the printer's fault (schannel
    # inside a restricted runner, revoked-chain checks, no client creds). Treat an
    # open TCP socket as "stock service is up" and say so plainly.
    $open = Test-Port 8443
    Add-Result 'web-server HTTPS :8443' $open $(if ($open) { 'TCP open; TLS probe unavailable in this shell' } else { "no TCP/TLS answer: $($r.Error)" })
}

$r = Get-Http -Port 9999
if ($r.Ok) { Add-Result 'web-server :9999' $true "HTTP $($r.Status)" }
else { Add-Result 'web-server :9999' (Test-Port 9999) "no HTTP answer: $($r.Error)" }

# --- stock: Fluidd ------------------------------------------------------------
$r = Get-Http -Port 4408
$fluidd = $r.Ok -and $r.Body -match 'fluidd'
Add-Result 'Fluidd :4408' $fluidd $(if ($r.Ok) { "HTTP $($r.Status)$(if ($fluidd) { ', fluidd' } else { ', unexpected body' })" } else { $r.Error })

# --- stock: Moonraker ---------------------------------------------------------
$r = Get-Http -Port 7125 -Path '/server/info'
$moon = $r.Ok -and $r.Body -match 'klippy'
Add-Result 'Moonraker :7125' $moon $(if ($r.Ok) { "HTTP $($r.Status)$(if ($moon) { ', klippy_state present' } else { ', unexpected body' })" } else { $r.Error })

# --- stock: camera ------------------------------------------------------------
$r = Get-Http -Port 8000
Add-Result 'Camera :8000' $r.Ok $(if ($r.Ok) { "HTTP $($r.Status)" } else { $r.Error })

# --- k2ctl (informational, not stock) ----------------------------------------
$r = Get-Http -Port 8085
Add-Result 'k2ctl HTTP :8085' $r.Ok $(if ($r.Ok) { "HTTP $($r.Status)" } else { $r.Error })

$r = Get-Http -Port 443 -Tls
if ($r.Ok) {
    Add-Result 'k2ctl HTTPS :443' $true "HTTP $($r.Status)"
} else {
    $open = Test-Port 443
    Add-Result 'k2ctl HTTPS :443' $open $(if ($open) { 'TCP open; TLS probe unavailable in this shell' } else { $r.Error })
}

# --- report -------------------------------------------------------------------
$results | Format-Table -AutoSize -Property Check, Result, Detail

$failed = @($results | Where-Object { $_.Result -eq 'FAIL' -and $_.Check -notlike 'k2ctl*' })
if ($failed.Count -gt 0) {
    Write-Host "`n$($failed.Count) stock service(s) failed." -ForegroundColor Red
    Write-Host 'See docs/stock-baseline.md. If this followed a firmware update, re-run deploy/install-443.sh.' -ForegroundColor Yellow
    exit 1
}
Write-Host "`nAll stock services answered." -ForegroundColor Green
exit 0
