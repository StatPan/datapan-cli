param(
    [string]$Datapan = "",
    [string]$CLIVersion = "",
    [string]$CLIRevision = "",
    [string]$PointerRevision = "",
    [string]$ExpectedPayloadRevision = "",
    [string]$ExpectedRegistrySHA256 = "",
    [string]$ExpectedManifestSHA256 = "",
    [ValidateSet("linux", "macos", "windows")]
    [string]$Platform = "linux",
    [string]$RunnerImage = "",
    [string]$InstallerAsset = "",
    [string]$InstallerSHA256 = "",
    [string]$RollbackTargetRevision = "",
    [string]$WorkDir = "",
    [ValidateRange(1, 3)]
    [int]$DistributionAttempts = 3,
    [ValidateRange(0, 30)]
    [int]$DistributionRetryDelaySeconds = 5,
    [switch]$Help
)

$ErrorActionPreference = "Stop"

if ($Help) {
    Write-Output "Usage: pwsh scripts/smoke-consumer-proof.ps1 -Datapan PATH -CLIVersion vX.Y.Z -CLIRevision SHA -PointerRevision SHA -ExpectedPayloadRevision SHA -ExpectedRegistrySHA256 SHA256 -ExpectedManifestSHA256 SHA256 -Platform linux|macos|windows -InstallerAsset NAME -InstallerSHA256 SHA256 [-RunnerImage NAME] [-RollbackTargetRevision SHA] [-WorkDir DIR] [-DistributionAttempts 1..3] [-DistributionRetryDelaySeconds 0..30]"
    exit 0
}

function Assert-HexRevision {
    param([string]$Name, [string]$Value)
    if ([string]::IsNullOrWhiteSpace($Value) -or $Value -notmatch "^[a-fA-F0-9]{40}([a-fA-F0-9]{24})?$") {
        throw "$Name must be a 40- or 64-character hex revision, got: $Value"
    }
}

function Assert-HexSHA256 {
    param([string]$Name, [string]$Value)
    if ([string]::IsNullOrWhiteSpace($Value) -or $Value -notmatch "^[a-fA-F0-9]{64}$") {
        throw "$Name must be a 64-character hex SHA-256, got: $Value"
    }
}

function Write-Utf8NoBom {
    param([string]$Path, [string]$Content)
    $utf8NoBom = [System.Text.UTF8Encoding]::new($false)
    [System.IO.File]::WriteAllText($Path, $Content, $utf8NoBom)
}

function Get-FileSha256Lower {
    param([string]$Path)
    return (Get-FileHash -LiteralPath $Path -Algorithm SHA256).Hash.ToLowerInvariant()
}

foreach ($entry in @(
    @{ Name = "Datapan"; Value = $Datapan },
    @{ Name = "CLIVersion"; Value = $CLIVersion },
    @{ Name = "InstallerAsset"; Value = $InstallerAsset }
)) {
    if ([string]::IsNullOrWhiteSpace($entry.Value)) {
        throw "Required parameter missing: -$($entry.Name)"
    }
}

Assert-HexRevision "CLIRevision" $CLIRevision
Assert-HexRevision "PointerRevision" $PointerRevision
Assert-HexRevision "ExpectedPayloadRevision" $ExpectedPayloadRevision
Assert-HexSHA256 "ExpectedRegistrySHA256" $ExpectedRegistrySHA256
Assert-HexSHA256 "ExpectedManifestSHA256" $ExpectedManifestSHA256
Assert-HexSHA256 "InstallerSHA256" $InstallerSHA256
if (-not [string]::IsNullOrWhiteSpace($RollbackTargetRevision)) {
    Assert-HexRevision "RollbackTargetRevision" $RollbackTargetRevision
}

$Datapan = [System.IO.Path]::GetFullPath($Datapan)
if (-not (Test-Path -LiteralPath $Datapan)) {
    throw "datapan binary not found: $Datapan"
}
if ([string]::IsNullOrWhiteSpace($WorkDir)) {
    $WorkDir = Join-Path ([System.IO.Path]::GetTempPath()) ("datapan-consumer-proof-" + [System.Guid]::NewGuid().ToString("N"))
}
$WorkDir = [System.IO.Path]::GetFullPath($WorkDir)
New-Item -ItemType Directory -Path $WorkDir -Force | Out-Null

$cliRevLower = $CLIRevision.ToLowerInvariant()
$pointerRevLower = $PointerRevision.ToLowerInvariant()
$payloadRevLower = $ExpectedPayloadRevision.ToLowerInvariant()
$regShaLower = $ExpectedRegistrySHA256.ToLowerInvariant()
$manifestShaLower = $ExpectedManifestSHA256.ToLowerInvariant()
$installerShaLower = $InstallerSHA256.ToLowerInvariant()
$rollbackRevLower = $RollbackTargetRevision.ToLowerInvariant()
$releaseAPIURL = "https://huggingface.co/api/datasets/StatPan/datapan-registry/revision/$pointerRevLower"

function Invoke-DatapanJSON {
    param(
        [string[]]$CommandArgs,
        [ValidateRange(1, 3)]
        [int]$MaxDistributionAttempts = 1
    )
    for ($attempt = 1; $attempt -le $MaxDistributionAttempts; $attempt++) {
        $lines = & $Datapan @CommandArgs 2>&1
        $exitCode = $LASTEXITCODE
        $text = $lines -join "`n"
        if ($text.Contains("smoke-secret-do-not-print")) {
            throw "credential leaked from datapan $($CommandArgs -join ' ')"
        }
        if ($exitCode -eq 0) {
            try {
                return ConvertFrom-Json -InputObject $text
            } catch {
                throw "datapan $($CommandArgs -join ' ') did not return JSON: $($_.Exception.Message)`n$text"
            }
        }
        $failure = $null
        try {
            $failure = ConvertFrom-Json -InputObject $text
        } catch {
            # Non-JSON failures are not retryable.
        }
        $retryable = (
            $CommandArgs.Count -gt 0 -and
            $CommandArgs[0] -eq "init" -and
            $null -ne $failure -and
            [string]$failure.error -eq "registry_distribution_failed" -and
            [string]$failure.category -eq "distribution_timeout"
        )
        if (-not $retryable -or $attempt -ge $MaxDistributionAttempts) {
            throw "datapan $($CommandArgs -join ' ') failed with exit code $exitCode`n$text"
        }
        $delay = $DistributionRetryDelaySeconds * $attempt
        Write-Warning "Registry distribution timed out on init attempt $attempt/$MaxDistributionAttempts; retrying after ${delay}s"
        if ($delay -gt 0) {
            Start-Sleep -Seconds $delay
        }
    }
}

function Assert-NoCredentialLeak {
    param([string[]]$Paths)
    foreach ($path in $Paths) {
        if (-not (Test-Path -LiteralPath $path)) {
            throw "credential leak check target not found: $path"
        }
        $text = [System.IO.File]::ReadAllText([System.IO.Path]::GetFullPath($path))
        if ($text.Contains("smoke-secret-do-not-print")) {
            throw "credential leaked into generated artifact: $path"
        }
    }
}

function Invoke-DatapanHealthReceipt {
    param(
        [string]$Dataset,
        [string]$Operation,
        [string]$OutputPath
    )
    foreach ($name in @("DATAPAN_DATA_GO_KR_KEY", "DATA_PORTAL_API_KEY", "DATA_GO_KR_SERVICE_KEY")) {
        Remove-Item "Env:$name" -ErrorAction SilentlyContinue
    }
    $lines = & $Datapan "verify" "--ref" $Dataset "--operation" $Operation "--health" "--output" $OutputPath "--json" 2>&1
    $exitCode = $LASTEXITCODE
    $text = $lines -join "`n"
    if ($text.Contains("smoke-secret-do-not-print")) {
        throw "credential leaked from health receipt invocation"
    }
    if ($exitCode -ne 3) {
        throw "credential-free health receipt should exit 3 (skipped), got $exitCode`n$text"
    }
    if (-not (Test-Path -LiteralPath $OutputPath)) {
        throw "health receipt was not written: $OutputPath"
    }
    $stdoutReceipt = ConvertFrom-Json -InputObject $text
    $receipt = Get-Content -LiteralPath $OutputPath -Raw | ConvertFrom-Json
    if ($stdoutReceipt.probe_id -ne $receipt.probe_id -or
        $receipt.schema_version -ne "datapan.health-probe.v1" -or
        $receipt.assessment.outcome -ne "skipped" -or
        $receipt.assessment.category -ne "credential_missing" -or
        $receipt.execution.attempted -ne $false -or
        $receipt.observation.data_presence -ne "not_observed" -or
        $receipt.redaction.credentials_removed -ne $true -or
        $receipt.redaction.query_values_removed -ne $true -or
        $receipt.redaction.response_rows_removed -ne $true -or
        [string]$receipt.registry.dataset_revision -ne $payloadRevLower -or
        [string]$receipt.registry.registry_sha256 -ne $regShaLower -or
        [string]$receipt.registry.manifest_sha256 -ne $manifestShaLower) {
        throw "health receipt did not preserve expected pinned Registry binding"
    }
    Assert-NoCredentialLeak @($OutputPath)
    return $receipt
}

$installResult = "failed"
$installReason = "install_failed"
$doctorExecution = "not_run"
$doctorResult = "not_observed"
$doctorReason = "install_failed"
$outcomeStatus = "manual_hold"
$outcomeReason = "no_safe_target"
$journeyOk = $false
$dryRunRedacted = $false
$credentialLeak = $false
$failureMessage = ""
$specsCount = 0
$datasetId = ""
$operationId = ""

Push-Location $WorkDir
try {
    # 1. Pinned immutable Hugging Face distribution install
    try {
        $init = Invoke-DatapanJSON -CommandArgs @("init", "--release-url", $releaseAPIURL, "--json") -MaxDistributionAttempts $DistributionAttempts
        if (-not $init.ok -or -not $init.ready_for_search) {
            throw "init_not_ready"
        }
        $provenancePath = Join-Path $WorkDir ".datapan/registry-install.json"
        if (-not (Test-Path -LiteralPath $provenancePath)) {
            throw "missing_install_provenance"
        }
        $prov = Get-Content -LiteralPath $provenancePath -Raw | ConvertFrom-Json
        if ([string]$prov.distribution -ne "huggingface_dataset") {
            throw "unexpected_distribution"
        }
        if ([string]$prov.dataset_id -ne "StatPan/datapan-registry") {
            throw "unexpected_dataset_id"
        }
        if (([string]$prov.dataset_revision).ToLowerInvariant() -ne $payloadRevLower) {
            throw "payload_revision_mismatch"
        }
        if (([string]$prov.registry_sha256).ToLowerInvariant() -ne $regShaLower) {
            throw "registry_sha256_mismatch"
        }
        if (([string]$prov.release_manifest_sha256).ToLowerInvariant() -ne $manifestShaLower) {
            throw "manifest_sha256_mismatch"
        }
        $installResult = "succeeded"
        $installReason = "succeeded"
    } catch {
        $failureMessage = $_.Exception.Message
        $installResult = "failed"
        if ($failureMessage -match "^[a-z0-9_]+$") {
            $installReason = $failureMessage
        } else {
            $installReason = "install_failed"
        }
        $doctorExecution = "not_run"
        $doctorResult = "not_observed"
        $doctorReason = $installReason
    }

    # 2. Doctor compatibility check (only if install succeeded)
    if ($installResult -eq "succeeded") {
        try {
            $doctor = Invoke-DatapanJSON -CommandArgs @("doctor", "--json")
            if (-not $doctor.ok -or -not $doctor.ready_for_search -or $doctor.registry.specs -lt 1) {
                throw "doctor_not_ready"
            }
            if (-not $doctor.registry_release.provenance_present -or $doctor.registry_release.registry_digest_matches -ne $true) {
                throw "doctor_provenance_mismatch"
            }
            $specsCount = [int]$doctor.registry.specs
            $doctorExecution = "completed"
            $doctorResult = "compatible"
            $doctorReason = "compatible"
        } catch {
            $failureMessage = $_.Exception.Message
            $doctorExecution = "completed"
            $doctorResult = "incompatible"
            if ($failureMessage -match "^[a-z0-9_]+$") {
                $doctorReason = $failureMessage
            } else {
                $doctorReason = "incompatible"
            }
        }
    }

    # 3. Consumer journey (only if install & doctor succeeded)
    if ($installResult -eq "succeeded" -and $doctorResult -eq "compatible") {
        try {
            $ready = Invoke-DatapanJSON @("ready", "--limit", "1", "--json")
            if (-not $ready.ok -or $ready.count -ne 1) {
                throw "ready returned no call-ready operation"
            }
            $datasetId = [string]$ready.results[0].id
            $operationId = [string]$ready.results[0].default_operation
            if ([string]::IsNullOrWhiteSpace($datasetId) -or [string]::IsNullOrWhiteSpace($operationId)) {
                throw "ready result missing dataset or operation id"
            }

            $search = Invoke-DatapanJSON @("search", $datasetId, "--limit", "10", "--json")
            $searchIDs = @($search.results | ForEach-Object { [string]$_.id })
            if (-not $search.ok -or $search.registry_trust.integrity -ne "verified" -or $datasetId -notin $searchIDs) {
                throw "search did not rediscover selected dataset with verified trust"
            }

            $show = Invoke-DatapanJSON @("show", $datasetId, "--json")
            if (-not $show.ok -or $show.registry_trust.integrity -ne "verified") {
                throw "show did not preserve verified trust"
            }

            $try = Invoke-DatapanJSON @("try", $datasetId, "--operation", $operationId, "--json")
            if (-not $try.ok -or -not $try.call_ready -or [string]::IsNullOrWhiteSpace($try.commands.get)) {
                throw "try did not create call-ready plan"
            }

            $paramsPath = Join-Path $WorkDir "selected.params.json"
            $params = Invoke-DatapanJSON @("params", $datasetId, "--operation", $operationId, "--output", $paramsPath, "--json")
            $paramsProvPath = "$paramsPath.datapan-provenance.json"
            $paramsProv = Get-Content -LiteralPath $paramsProvPath -Raw | ConvertFrom-Json
            $paramsSHA = Get-FileSha256Lower $paramsPath
            if (-not $params.ok -or $params.registry_trust.integrity -ne "verified" -or
                $paramsProv.schema_version -ne "datapan.generated-artifact-provenance.v1" -or
                $paramsProv.artifact.sha256 -ne $paramsSHA) {
                throw "params provenance mismatch"
            }
            Assert-NoCredentialLeak @($paramsPath, $paramsProvPath)

            $env:DATAPAN_DATA_GO_KR_KEY = "smoke-secret-do-not-print"
            $dryRun = Invoke-DatapanJSON @("get", $datasetId, "--operation", $operationId, "--params-file", $paramsPath, "--dry-run", "--json")
            if (-not $dryRun.ok -or -not $dryRun.dry_run -or $dryRun.url -notmatch "REDACTED") {
                throw "dry-run did not redact credential"
            }
            $dryRunRedacted = $true

            $healthReceiptPath = Join-Path $WorkDir "health-probe-receipt.json"
            $null = Invoke-DatapanHealthReceipt -Dataset $datasetId -Operation $operationId -OutputPath $healthReceiptPath

            $exportPath = Join-Path $WorkDir "selected.openapi.json"
            $export = Invoke-DatapanJSON @("export", "--format", "openapi", $datasetId, "--operation", $operationId, "--output", $exportPath, "--json")
            $exportProvPath = "$exportPath.datapan-provenance.json"
            $exportProv = Get-Content -LiteralPath $exportProvPath -Raw | ConvertFrom-Json
            $exportSHA = Get-FileSha256Lower $exportPath
            if (-not $export.ok -or $export.registry_trust.integrity -ne "verified" -or
                $exportProv.schema_version -ne "datapan.generated-artifact-provenance.v1" -or
                $exportProv.artifact.sha256 -ne $exportSHA) {
                throw "export provenance mismatch"
            }
            Assert-NoCredentialLeak @($exportPath, $exportProvPath)

            $kitDir = Join-Path $WorkDir "kit"
            $kit = Invoke-DatapanJSON @("kit", $datasetId, "--operation", $operationId, "--output-dir", $kitDir, "--json")
            if (-not $kit.ok) {
                throw "kit generation failed"
            }
            $kitFiles = @($kit.files | ForEach-Object { [string]$_.path })
            Assert-NoCredentialLeak $kitFiles

            $journeyOk = $true
        } catch {
            $failureMessage = $_.Exception.Message
            if ($failureMessage -match "credential leaked") {
                $credentialLeak = $true
            }
            $doctorExecution = "completed"
            $doctorResult = "incompatible"
            $doctorReason = "journey_failed"
        }
    }

    # 4. Determine outcome & rollback state strictly per schema
    if ($installResult -eq "succeeded" -and $doctorResult -eq "compatible" -and $journeyOk) {
        $outcomeStatus = "compatible"
        $outcomeReason = "compatible"
        $rollbackObj = [ordered]@{
            state = "not_required"
        }
    } elseif (-not [string]::IsNullOrWhiteSpace($rollbackRevLower)) {
        $outcomeStatus = "failed"
        $outcomeReason = if ($installResult -eq "failed") { $installReason } else { $doctorReason }
        $rollbackObj = [ordered]@{
            state                    = "target_available"
            target_registry_revision = $rollbackRevLower
        }
    } else {
        $outcomeStatus = "manual_hold"
        $outcomeReason = "no_safe_target"
        $rollbackObj = [ordered]@{
            state = "no_safe_target"
        }
    }

    $observedAt = [DateTime]::UtcNow.ToString("yyyy-MM-ddTHH:mm:ssZ")
    $receiptID = "obs-$Platform-$($payloadRevLower.Substring(0, 8))-$([DateTime]::UtcNow.ToString('yyyyMMddHHmmss'))"

    $installObj = [ordered]@{
        execution      = "completed"
        result         = $installResult
        network_access = "published_registry_only"
    }
    if ($installResult -eq "failed") {
        $installObj["reason_code"] = $installReason
    }

    $doctorObj = [ordered]@{
        execution   = $doctorExecution
        result      = $doctorResult
        reason_code = $doctorReason
    }

    $receipt = [ordered]@{
        schema_version      = "datapan.registry-consumer-smoke-receipt.v1"
        receipt_id          = $receiptID
        observed_at         = $observedAt
        evidence_class      = "observed"
        completion_evidence = $true
        cli                 = [ordered]@{
            revision = $cliRevLower
            version  = $CLIVersion
        }
        registry            = [ordered]@{
            distribution    = "huggingface_dataset"
            dataset_id      = "StatPan/datapan-registry"
            revision        = $payloadRevLower
            registry_sha256 = $regShaLower
            manifest_sha256 = $manifestShaLower
        }
        install             = $installObj
        doctor              = $doctorObj
        outcome             = [ordered]@{
            status      = $outcomeStatus
            reason_code = $outcomeReason
        }
        rollback            = $rollbackObj
        redaction           = [ordered]@{
            credentials_removed   = $true
            query_values_removed  = $true
            response_rows_removed = $true
        }
    }

    $receiptPath = Join-Path $WorkDir "consumer-smoke-receipt.json"
    $receiptJSON = $receipt | ConvertTo-Json -Depth 6
    Write-Utf8NoBom -Path $receiptPath -Content $receiptJSON
    $receiptSHA256 = Get-FileSha256Lower $receiptPath

    $manifest = [ordered]@{
        schema_version   = "datapan.registry-consumer-proof-harness.v1"
        os               = $Platform
        runner_image     = $RunnerImage
        cli_version      = $CLIVersion
        cli_revision     = $cliRevLower
        installer_asset  = $InstallerAsset
        installer_sha256 = $installerShaLower
        pointer_revision = $pointerRevLower
        payload_revision = $payloadRevLower
        registry_sha256  = $regShaLower
        manifest_sha256  = $manifestShaLower
        specs_count      = $specsCount
        journey_ok       = $journeyOk
        dry_run_redacted = $dryRunRedacted
        credential_leak  = $credentialLeak
        outcome_status   = $outcomeStatus
        receipt_id       = $receiptID
        receipt_sha256   = $receiptSHA256
        observed_at      = $observedAt
    }
    if (-not [string]::IsNullOrWhiteSpace($failureMessage)) {
        $manifest["failure_detail"] = $failureMessage
    }
    $manifestPath = Join-Path $WorkDir "harness-manifest.json"
    $manifestJSON = $manifest | ConvertTo-Json -Depth 4
    Write-Utf8NoBom -Path $manifestPath -Content $manifestJSON

    Write-Output $manifestJSON

    if ($outcomeStatus -ne "compatible") {
        Write-Error "consumer proof outcome is $outcomeStatus (reason: $outcomeReason, detail: $failureMessage)"
        exit 1
    }
} finally {
    Remove-Item Env:DATAPAN_DATA_GO_KR_KEY -ErrorAction SilentlyContinue
    Pop-Location
}
