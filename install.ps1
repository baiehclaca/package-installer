& {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'
    if ($env:OS -ne 'Windows_NT') {
        throw 'Use the shell installer on macOS and Linux.'
    }

    $release = 'v0.1.0'
    $baseUrl = "https://github.com/baiehclaca/package-installer/releases/download/$release"
    $architecture = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
    switch ($architecture) {
        'X64' { $asset = 'package-install-windows-amd64.exe' }
        'Arm64' { $asset = 'package-install-windows-arm64.exe' }
        default { throw 'Package Installer requires x64 or ARM64 Windows.' }
    }

    $root = Join-Path $env:LOCALAPPDATA 'PackageInstaller'
    $staging = Join-Path $root ([guid]::NewGuid().ToString())
    New-Item -ItemType Directory -Path $staging -Force | Out-Null
    $manifest = Join-Path $staging 'SHA256SUMS'
    $binary = Join-Path $staging 'install.exe'
    try {
        Invoke-WebRequest -UseBasicParsing -Uri "$baseUrl/SHA256SUMS" -OutFile $manifest
        $pattern = '^([a-fA-F0-9]{64})\s+' + [regex]::Escape($asset) + '$'
        $checksums = @(Select-String -LiteralPath $manifest -Pattern $pattern)
        if ($checksums.Count -ne 1) {
            throw "Missing or duplicate checksum for $asset."
        }
        $expected = $checksums[0].Matches[0].Groups[1].Value

        Invoke-WebRequest -UseBasicParsing -Uri "$baseUrl/$asset" -OutFile $binary
        if ((Get-FileHash -LiteralPath $binary -Algorithm SHA256).Hash -ne $expected) {
            throw "Checksum mismatch for $asset."
        }
        Move-Item -LiteralPath $binary -Destination (Join-Path $root 'install.exe') -Force

        $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
        if (($userPath -split ';') -notcontains $root) {
            $updatedPath = (@($userPath, $root) | Where-Object { $_ }) -join ';'
            [Environment]::SetEnvironmentVariable('Path', $updatedPath, 'User')
        }
        if (($env:Path -split ';') -notcontains $root) {
            $env:Path = "$root;$env:Path"
        }
        Write-Host 'Package Installer is ready. Try install chrome.'
    }
    finally {
        foreach ($file in @($manifest, $binary)) {
            if (Test-Path -LiteralPath $file -PathType Leaf) {
                Remove-Item -LiteralPath $file
            }
        }
        Remove-Item -LiteralPath $staging
    }
}
