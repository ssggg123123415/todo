# GAP-04 隔离验收取证脚本（一次性执行，不属于产品代码）
# 基线提交：1afb196（develop 当前 HEAD）
# 约束：不执行 git 操作；不写 services/api/data/app.db；不启动客户端 GUI / 浏览器。
# 服务端仅监听 127.0.0.1:18090-18093，使用全新临时库，结束后删除临时库与临时进程。

$ErrorActionPreference = "Stop"
$ProgressPreference = "SilentlyContinue"

$Repo = "f:\sgsgsg\todo\project"
$Evidence = Join-Path $Repo "evidence\GAP-04-2026-12-20"
$TempRoot = Join-Path $env:TEMP "gap04-2026-12-20"
$ServerExe = Join-Path $TempRoot "todo-api-gap04.exe"
$DbPath = Join-Path $TempRoot "gap04-todo.db"
$ClientDir = Join-Path $TempRoot "client"
$Password = "gap04-pass-2026"
$DeviceKey = "gap04-device-key-A"
$DisplayName = "GAP04-PC-A"

New-Item -ItemType Directory -Force -Path $Evidence | Out-Null
if (Test-Path $TempRoot) { Remove-Item -Recurse -Force $TempRoot }
New-Item -ItemType Directory -Force -Path $TempRoot | Out-Null
New-Item -ItemType Directory -Force -Path $ClientDir | Out-Null

$envFile = Join-Path $Evidence "01-执行环境.txt"
$ServerLog = Join-Path $Evidence "02-server.log"
$ServerErr = Join-Path $Evidence "02-server-stderr.log"
Set-Content -Path $ServerLog -Value "" -NoNewline
Set-Content -Path $ServerErr -Value "" -NoNewline

$appDb = Join-Path $Repo "services\api\data\app.db"
$appDbHashBefore = if (Test-Path $appDb) { (Get-FileHash $appDb -Algorithm SHA256).Hash } else { "<absent>" }

$script:Failures = New-Object System.Collections.Generic.List[string]
$startedAt = Get-Date -Format "yyyy-MM-dd HH:mm:ss zzz"
$envLines = New-Object System.Collections.Generic.List[string]
$envLines.Add("GAP-04 隔离验收执行环境")
$envLines.Add("执行时间（开始）: $startedAt")
$envLines.Add("基线提交: 1afb196（develop 当前 HEAD）")
$envLines.Add("仓库: $Repo")
$envLines.Add("Go: $(& go version)")
$envLines.Add("服务端构建命令: go build -o $ServerExe .（工作目录 services/api）")
$envLines.Add("端口候选: 18090-18093")
$envLines.Add("临时库 TODO_DB_PATH: $DbPath（用完删除）")
$envLines.Add("迁移目录 TODO_MIGRATIONS_DIR: $(Join-Path $Repo 'db')")
$envLines.Add("OpenAPI TODO_OPENAPI_PATH: $(Join-Path $Repo 'openapi\openapi.yaml')")
$envLines.Add("客户端取证目录 GAP04_CLIENT_DIR: $ClientDir（临时 settings.json / local.db，用完删除）")
$envLines.Add("客户端证据输出 GAP04_EVIDENCE_OUT: $Evidence")
$envLines.Add("隔离账号密码: $Password（仅临时库）")
$envLines.Add("设备键: $DeviceKey")
$envLines.Add("app.db SHA256（前）: $appDbHashBefore")

function Check {
    param([string]$LogFile, [string]$Name, [bool]$Condition, [string]$Detail)
    $tag = if ($Condition) { "PASS" } else { "FAIL" }
    Add-Content -Path $LogFile -Value ("ASSERT [{0}] {1} :: {2}" -f $tag, $Name, $Detail) -Encoding utf8
    if (-not $Condition) { $script:Failures.Add("$Name :: $Detail") }
}

function New-CaseLog {
    param([string]$Path, [string]$Title)
    $header = @(
        "# $Title",
        "baselineCommit: 1afb196",
        "startedAt: $startedAt",
        "server: http://127.0.0.1:$port",
        "tempDb: $DbPath",
        "客户端取证目录: $ClientDir",
        ""
    ) -join "`r`n"
    Set-Content -Path $Path -Value $header -Encoding utf8
}

function Invoke-Api {
    param(
        [string]$LogFile,
        [string]$Step,
        [string]$Method,
        [string]$Path,
        [object]$Body,
        [string]$Token
    )
    $url = "$base$Path"
    $headers = @{ "X-Api-Version" = "1" }
    if ($Token) { $headers["Authorization"] = "Bearer $Token" }
    $json = $null
    if ($null -ne $Body) { $json = $Body | ConvertTo-Json -Compress -Depth 6 }
    $resp = $null
    $errorText = ""
    try {
        $params = @{ Uri = $url; Method = $Method; Headers = $headers; SkipHttpErrorCheck = $true; TimeoutSec = 30 }
        if ($null -ne $json) {
            $params["Body"] = $json
            $params["ContentType"] = "application/json"
        }
        $resp = Invoke-WebRequest @params
    } catch {
        $resp = $null
        $errorText = $_.Exception.Message
    }
    $status = if ($resp) { [int]$resp.StatusCode } else { -1 }
    $content = if ($resp) { [string]$resp.Content } else { "<no response: $errorText>" }
    $maskedToken = if ($Token) { $Token.Substring(0, [Math]::Min(8, $Token.Length)) + "…(redacted)" } else { "<none>" }
    $trace = @(
        "",
        "### $Step",
        ("TIME     " + (Get-Date -Format "yyyy-MM-dd HH:mm:ss.fff")),
        ("REQUEST  " + $Method + " " + $url),
        ("HEADERS  X-Api-Version: 1; Authorization: Bearer " + $maskedToken + $(if ($null -ne $json) { "; Content-Type: application/json" } else { "" })),
        ("BODY     " + $(if ($null -ne $json) { $json } else { "<empty>" })),
        ("RESPONSE " + $status),
        ("BODY     " + $content)
    ) -join "`r`n"
    Add-Content -Path $LogFile -Value $trace -Encoding utf8
    $parsed = $null
    if ($content) {
        try { $parsed = $content | ConvertFrom-Json } catch { $parsed = $null }
    }
    return [pscustomobject]@{ Status = $status; Content = $content; Json = $parsed }
}

function Dump-Db {
    param([string]$LogFile, [string]$Label)
    Push-Location (Join-Path $Repo "services\api")
    try {
        $out = & go run ./cmd/gap04-query $Label 2>&1 | Out-String
        $code = $LASTEXITCODE
    } finally {
        Pop-Location
    }
    Add-Content -Path $LogFile -Value ("`r`n$ go run ./cmd/gap04-query " + $Label + "`r`n" + $out) -Encoding utf8
    Check $LogFile "设备绑定表/会话表查询 $Label" ($code -eq 0) "go run exit=$code"
}

function Invoke-ClientTest {
    param([string]$LogFile, [string]$RunPattern, [string]$Note)
    Push-Location (Join-Path $Repo "apps\windows")
    try {
        $out = & go test ./internal/app -run $RunPattern -v -count=1 2>&1 | Out-String
        $code = $LASTEXITCODE
    } finally {
        Pop-Location
    }
    $command = "$ go test ./internal/app -run '$RunPattern' -v -count=1"
    Add-Content -Path $LogFile -Value ("`r`n" + $command + "$(if ($Note) { '   # ' + $Note } else { '' })`r`n" + $out) -Encoding utf8
    Check $LogFile "客户端壳层取证 $RunPattern" ($code -eq 0) "go test exit=$code"
}

# ---------- 构建并启动隔离服务端 ----------
$port = $null
$portNotes = New-Object System.Collections.Generic.List[string]
foreach ($candidate in 18090..18093) {
    $inUse = $false
    try {
        $inUse = [bool](Get-NetTCPConnection -LocalPort $candidate -ErrorAction SilentlyContinue)
    } catch {
        $inUse = $false
    }
    $portNotes.Add("${candidate}: " + $(if ($inUse) { "占用" } else { "空闲" }))
    if (-not $inUse -and -not $port) { $port = $candidate }
}
if (-not $port) { throw "18090-18093 均被占用，无法建立隔离环境" }
$base = "http://127.0.0.1:$port"
$envLines.Add("服务端监听: 127.0.0.1:$port")
$envLines.Add("端口探测: " + ($portNotes -join "，") + "；选用 $port")

Push-Location (Join-Path $Repo "services\api")
try {
    $buildOut = & go build -o $ServerExe . 2>&1 | Out-String
    $buildCode = $LASTEXITCODE
} finally {
    Pop-Location
}
if ($buildCode -ne 0) { throw "go build 失败：`r`n$buildOut" }
$envLines.Add("构建结果: exit=0（无输出即成功）")

$env:TODO_LISTEN_ADDR = "127.0.0.1:$port"
$env:TODO_DB_PATH = $DbPath
$env:TODO_MIGRATIONS_DIR = Join-Path $Repo "db"
$env:TODO_OPENAPI_PATH = Join-Path $Repo "openapi\openapi.yaml"

$proc = Start-Process -FilePath $ServerExe -WorkingDirectory $TempRoot `
    -RedirectStandardOutput $ServerLog -RedirectStandardError $ServerErr `
    -PassThru -WindowStyle Hidden

$ready = $false
for ($i = 0; $i -lt 100; $i++) {
    Start-Sleep -Milliseconds 200
    if ($proc.HasExited) { break }
    try {
        $health = Invoke-WebRequest -Uri "$base/api/healthz" -SkipHttpErrorCheck -TimeoutSec 2
        if ($health.StatusCode -eq 200) { $ready = $true; break }
    } catch {
    }
}
if (-not $ready) {
    $logText = if (Test-Path $ServerLog) { Get-Content $ServerLog -Raw } else { "" }
    throw "隔离服务端未就绪。server.log:`r`n$logText`r`nstderr:`r`n$(Get-Content $ServerErr -Raw)"
}
$envLines.Add("服务端 PID: $($proc.Id)")
$envLines.Add("就绪探测: GET $base/api/healthz -> 200")

# ---------- 用例① requestUnbind 202 + pending_unbind ----------
$case1 = Join-Path $Evidence "10-用例1-requestUnbind-202与pending_unbind.log"
New-CaseLog $case1 "用例①：requestUnbind 返回 202，设备进入 pending_unbind"

$setup = Invoke-Api $case1 "case1-01 setup" "POST" "/api/setup" @{ password = $Password; confirmPassword = $Password; timezone = "Asia/Shanghai" } ""
Check $case1 "setup 返回 201" ($setup.Status -eq 201) ("status=" + $setup.Status + " body=" + $setup.Content)
$token = $setup.Json.token
if (-not $token) { throw "setup 未返回会话 token" }

$bind = Invoke-Api $case1 "case1-02 bind device" "POST" "/api/device/bind" @{ deviceKey = $DeviceKey; displayName = $DisplayName } $token
Check $case1 "bind 返回 201" ($bind.Status -eq 201) ("status=" + $bind.Status + " body=" + $bind.Content)
$deviceId = $bind.Json.id
Check $case1 "绑定后设备状态 active" ($bind.Json.status -eq "active") ("status=" + $bind.Json.status)
Dump-Db $case1 "case1-after-bind"

$deviceActive = Invoke-Api $case1 "case1-03 GET /api/device（解绑前）" "GET" "/api/device" $null $token
Check $case1 "解绑前 GET /api/device 为 active" ($deviceActive.Status -eq 200 -and $deviceActive.Json.status -eq "active") ("status=" + $deviceActive.Status + " deviceStatus=" + $deviceActive.Json.status)

$request = Invoke-Api $case1 "case1-04 requestUnbind" "POST" "/api/device/unbind-requests" $null $token
Check $case1 "requestUnbind 返回 202" ($request.Status -eq 202) ("status=" + $request.Status + " body=" + $request.Content)
Check $case1 "requestUnbind 响应 status=pending_unbind" ($request.Json.status -eq "pending_unbind") ("status=" + $request.Json.status)
Check $case1 "requestUnbind 响应 unbindRequestedAt 非空" ([bool]$request.Json.unbindRequestedAt) ("unbindRequestedAt=" + $request.Json.unbindRequestedAt)

$devicePending = Invoke-Api $case1 "case1-05 GET /api/device（解绑请求后）" "GET" "/api/device" $null $token
Check $case1 "设备保持 pending_unbind" ($devicePending.Status -eq 200 -and $devicePending.Json.status -eq "pending_unbind") ("status=" + $devicePending.Status + " deviceStatus=" + $devicePending.Json.status)
Dump-Db $case1 "case1-after-request-unbind"

# ---------- 用例③ 断言 false 的 confirm 返回 409 ----------
$case3 = Join-Path $Evidence "30-用例3-confirm-409与pending_unbind保持.log"
New-CaseLog $case3 "用例③：断言 false 的 confirm 返回 409 LOCAL_DATA_PENDING，设备仍 pending_unbind"

$confirmFalse = Invoke-Api $case3 "case3-01 confirm localQueueEmpty=false draftEmpty=false" "POST" "/api/device/unbind-confirmations" @{ localQueueEmpty = $false; draftEmpty = $false } $token
Check $case3 "断言 false 的 confirm 返回 409" ($confirmFalse.Status -eq 409) ("status=" + $confirmFalse.Status + " body=" + $confirmFalse.Content)
Check $case3 "错误码为 LOCAL_DATA_PENDING" ($confirmFalse.Json.code -eq "LOCAL_DATA_PENDING") ("code=" + $confirmFalse.Json.code)

$deviceAfter409 = Invoke-Api $case3 "case3-02 GET /api/device（409 后）" "GET" "/api/device" $null $token
Check $case3 "409 后设备仍为 pending_unbind" ($deviceAfter409.Status -eq 200 -and $deviceAfter409.Json.status -eq "pending_unbind") ("status=" + $deviceAfter409.Status + " deviceStatus=" + $deviceAfter409.Json.status)
Dump-Db $case3 "case3-after-409"

# ---------- 用例② 客户端本地阻断 ----------
$case2 = Join-Path $Evidence "20-用例2-本地阻断不发请求.log"
New-CaseLog $case2 "用例②：客户端有积压或草稿时 confirm 被本地阻断，且不发出解绑请求"
Invoke-ClientTest $case2 "^TestGAP04EvidenceCase2LocalBlock$" "httptest 服务端记录命中次数；断言 serverHits=0"

# ---------- 用例③ 客户端映射（补充） ----------
$case3c = Join-Path $Evidence "31-用例3-客户端409映射.log"
New-CaseLog $case3c "用例③客户端侧：服务端 409 LOCAL_DATA_PENDING 时壳层返回 blocked 并恢复同步"
Invoke-ClientTest $case3c "^TestGAP04EvidenceCase3ServerRejectionMapping$" "断言 blocked=true、不持久化解绑态"

# ---------- 用例④ 客户端以 true/true 确认解绑 ----------
$case4 = Join-Path $Evidence "40-用例4-confirm-204与解绑态持久化.log"
New-CaseLog $case4 "用例④：队列/草稿为空的客户端以 true/true 断言确认解绑，服务端 204，解绑态持久化"
$env:GAP04_SERVER_URL = "$base/api"
$env:GAP04_DEVICE_TOKEN = $token
$env:GAP04_PASSWORD = $Password
$env:GAP04_DEVICE_KEY = $DeviceKey
$env:GAP04_SERVER_LOG = $ServerLog
$env:GAP04_CLIENT_DIR = $ClientDir
$env:GAP04_EVIDENCE_OUT = $Evidence
Invoke-ClientTest $case4 "^TestGAP04EvidenceCase4ConfirmSuccess$" "真实隔离服务端；断言 confirmed=true、token 删除、deviceUnbound=true、enginePaused=true"
Dump-Db $case4 "case4-after-client-confirm"

# ---------- 用例⑤ 旧会话 401 + 同键重绑 201 不撤销解绑 ----------
$case5 = Join-Path $Evidence "50-用例5-旧会话401与同键重绑201.log"
New-CaseLog $case5 "用例⑤：解绑后旧设备会话立即 401；同键重绑 201 不撤销客户端解绑态"

$oldDevice = Invoke-Api $case5 "case5-01 旧令牌 GET /api/device" "GET" "/api/device" $null $token
Check $case5 "旧设备会话立即 401（GET /api/device）" ($oldDevice.Status -eq 401) ("status=" + $oldDevice.Status + " body=" + $oldDevice.Content)

$oldPull = Invoke-Api $case5 "case5-02 旧令牌 GET /api/sync/pull" "GET" "/api/sync/pull?sinceSeq=0&limit=50" $null $token
Check $case5 "旧设备会话立即 401（GET /api/sync/pull）" ($oldPull.Status -eq 401) ("status=" + $oldPull.Status + " body=" + $oldPull.Content)

$login = Invoke-Api $case5 "case5-03 重新登录（显式重绑前置）" "POST" "/api/auth/login" @{ password = $Password } ""
Check $case5 "重新登录返回 200" ($login.Status -eq 200) ("status=" + $login.Status + " body=" + $login.Content)
$newToken = $login.Json.token
if (-not $newToken) { throw "重新登录未返回会话 token" }

$deviceNoActive = Invoke-Api $case5 "case5-04 GET /api/device（解绑后无激活设备）" "GET" "/api/device" $null $newToken
Check $case5 "解绑后 GET /api/device 为 null" ($deviceNoActive.Status -eq 200 -and $deviceNoActive.Content.Trim() -eq "null") ("status=" + $deviceNoActive.Status + " body=" + $deviceNoActive.Content)

$rebind = Invoke-Api $case5 "case5-05 同键重绑 bind" "POST" "/api/device/bind" @{ deviceKey = $DeviceKey; displayName = $DisplayName } $newToken
Check $case5 "同键重绑返回 201" ($rebind.Status -eq 201) ("status=" + $rebind.Status + " body=" + $rebind.Content)
Check $case5 "同键重绑复用原设备行" ($rebind.Json.id -eq $deviceId) ("reboundId=" + $rebind.Json.id + " originalId=" + $deviceId)
Check $case5 "同键重绑后设备 active" ($rebind.Json.status -eq "active") ("status=" + $rebind.Json.status)
Dump-Db $case5 "case5-after-same-key-rebind"

# 服务端 201 之后，客户端仍须保持解绑态且不自动登录/重绑。
Invoke-ClientTest $case5 "^TestGAP04EvidenceCase5NoAutoReloginAfterRebind$" "复用用例④的客户端目录；断言 201 后 deviceUnbound 仍 true、server log 无 login/bind"

$case4Log = Get-Content -Path $case4 -Raw -Encoding utf8
$case5Log = Get-Content -Path $case5 -Raw -Encoding utf8
Check $case5 "客户端解绑后 settings.deviceUnbound=true" ($case4Log -match '"deviceUnbound":true') "见 41-用例4-确认解绑后客户端settings.json"
Check $case5 "客户端恢复同步后无自动登录/重绑" (($case5Log -match '"loginRequests":0') -and ($case5Log -match '"bindRequests":0')) "见 51-用例5-同键重绑201后客户端settings.json"

# ---------- 清理与残留检查 ----------
try { Stop-Process -Id $proc.Id -Force -ErrorAction Stop } catch { }
try { Wait-Process -Id $proc.Id -Timeout 10 -ErrorAction SilentlyContinue } catch { }
Start-Sleep -Milliseconds 500

$leftProcs = @(Get-Process -Name "todo-api-gap04" -ErrorAction SilentlyContinue)
$portLeft = $false
try { $portLeft = [bool](Get-NetTCPConnection -LocalPort $port -ErrorAction SilentlyContinue) } catch { $portLeft = $false }

try { Remove-Item -Recurse -Force $TempRoot } catch { }
Start-Sleep -Milliseconds 300
$tempLeft = Test-Path $TempRoot
$dbLeftAfter = Test-Path $DbPath

$appDbHashAfter = if (Test-Path $appDb) { (Get-FileHash $appDb -Algorithm SHA256).Hash } else { "<absent>" }

$envLines.Add("Stop-Process 后残留进程数: " + $leftProcs.Count)
$envLines.Add("清理后端口 $port 仍被监听: " + $portLeft)
$envLines.Add("清理后临时库仍存在: " + $dbLeftAfter)
$envLines.Add("清理后临时目录仍存在: " + $tempLeft)
$envLines.Add("app.db SHA256（后）: $appDbHashAfter")
$envLines.Add("app.db 未被写: " + ($appDbHashBefore -eq $appDbHashAfter))
$envLines.Add("用例失败断言数: " + $script:Failures.Count)
$envLines.Add("执行时间（结束）: $(Get-Date -Format 'yyyy-MM-dd HH:mm:ss zzz')")
$envLines.Add("")
$envLines.Add("客户端取证命令（逐条）：")
$envLines.Add("  go test ./internal/app -run '^TestGAP04EvidenceCase2LocalBlock$' -v -count=1")
$envLines.Add("  go test ./internal/app -run '^TestGAP04EvidenceCase3ServerRejectionMapping$' -v -count=1")
$envLines.Add("  go test ./internal/app -run '^TestGAP04EvidenceCase4ConfirmSuccess$' -v -count=1")
$envLines.Add("  go test ./internal/app -run '^TestGAP04EvidenceCase5NoAutoReloginAfterRebind$' -v -count=1")
$envLines.Add("服务端/数据库命令：go build、go run ./cmd/gap04-query <label>、Invoke-WebRequest（见各用例日志 REQUEST/RESPONSE 段）")
Set-Content -Path $envFile -Value ($envLines -join "`r`n") -Encoding utf8

Write-Output "GAP04_EVIDENCE_DONE failures=$($script:Failures.Count) port=$port"
if ($script:Failures.Count -gt 0) {
    $script:Failures | ForEach-Object { Write-Output "FAILED_ASSERT: $_" }
    exit 1
}
exit 0
