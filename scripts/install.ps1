# PeerChirp installer for Windows.
#
#   irm https://github.com/Rasheek16/peerchirp/releases/latest/download/install.ps1 | iex
#
# Downloads the latest PeerChirp release for this computer, checks its SHA-256
# checksum, installs peerchirp.exe (and peerchirpw.exe, which starts it at
# sign-in without a window) into %LOCALAPPDATA%\Programs\PeerChirp, adds that
# folder to your user PATH, and runs `peerchirp setup`, which installs the
# PeerChirp plugin into every supported agent it finds (Claude Code, Codex,
# Hermes Agent: command line, editor extensions and desktop apps), makes
# PeerChirp start at sign-in, and starts it.
#
# Settings, all optional:
#   $env:PEERCHIRP_VERSION = '0.1.0'        install this version instead of the latest
#   $env:PEERCHIRP_INSTALL_DIR = '<dir>'    install peerchirp.exe here
#   $env:PEERCHIRP_NO_SETUP = '1'           only install peerchirp.exe; run `peerchirp setup` later
#   $env:PEERCHIRP_NO_MODIFY_PATH = '1'     do not change your user PATH
#   $env:PEERCHIRP_NO_AUTOSTART = '1'       do not start PeerChirp at sign-in
#   $env:PEERCHIRP_DOWNLOAD_URL = '<url>'   download from this folder instead of GitHub
#
# Everything runs inside Install-PeerChirp, called on the last line: the script
# never calls exit, which would close the window it was pasted into.

function Get-PeerChirpArch {
    $arch = $null
    try {
        $arch = [System.Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()
    } catch {
        $arch = $env:PROCESSOR_ARCHITEW6432
        if (-not $arch) { $arch = $env:PROCESSOR_ARCHITECTURE }
    }
    switch ($arch) {
        { $_ -in 'X64', 'AMD64' } { return 'amd64' }
        'ARM64' { return 'arm64' }
        default { throw "PeerChirp is built for 64-bit Windows on x64 and ARM64; this computer reports $arch." }
    }
}

# Add-PeerChirpToUserPath adds $Dir to the user PATH in the registry, keeping
# the value's type, so entries such as %USERPROFILE%\bin stay unexpanded.
# $SubKey exists for tests; it is Environment for real installs.
function Add-PeerChirpToUserPath {
    param([string]$Dir, [string]$SubKey = 'Environment')
    $key = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey($SubKey)
    try {
        $current = $key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
        $kind = [Microsoft.Win32.RegistryValueKind]::ExpandString
        if ($current) { $kind = $key.GetValueKind('Path') }
        $entries = @($current -split ';' | Where-Object { $_ })
        $expanded = @($entries | ForEach-Object { [Environment]::ExpandEnvironmentVariables($_).TrimEnd('\') })
        if ($expanded -contains $Dir.TrimEnd('\')) { return $false }
        $key.SetValue('Path', (@($entries) + $Dir) -join ';', $kind)
    } finally {
        $key.Close()
    }
    return $true
}

# Publish-PeerChirpEnvironment tells running programs, such as Explorer, that
# the user environment changed, so new terminals see the new PATH.
function Publish-PeerChirpEnvironment {
    if (-not ('PeerChirp.NativeMethods' -as [Type])) {
        Add-Type -Namespace PeerChirp -Name NativeMethods -MemberDefinition @'
[DllImport("user32.dll", SetLastError = true, CharSet = CharSet.Auto)]
public static extern IntPtr SendMessageTimeout(IntPtr hWnd, uint Msg, UIntPtr wParam, string lParam, uint fuFlags, uint uTimeout, out UIntPtr lpdwResult);
'@
    }
    $result = [UIntPtr]::Zero
    [void][PeerChirp.NativeMethods]::SendMessageTimeout([IntPtr]0xffff, 0x1a, [UIntPtr]::Zero, 'Environment', 2, 5000, [ref]$result)
}

# Move a PeerChirp program out of the way so a new copy can take its name,
# and return where it went ($null when there was nothing to move). The
# usual place is <name>.old; when an earlier update's copy there still runs
# in an agent session, it gets a name of its own. The daemon deletes these
# leftovers once nothing runs them.
function Move-PeerChirpAside {
    param([string]$Path)
    if (-not (Test-Path $Path)) { return $null }
    $aside = "$Path.old"
    Remove-Item $aside -Force -ErrorAction SilentlyContinue
    if (Test-Path $aside) { $aside = "$Path.$([Guid]::NewGuid().ToString('N').Substring(0, 8)).old" }
    Move-Item $Path $aside
    return $aside
}

function Install-PeerChirp {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $repo = 'Rasheek16/peerchirp'
    $arch = Get-PeerChirpArch
    if ($env:PEERCHIRP_DOWNLOAD_URL) {
        $base = $env:PEERCHIRP_DOWNLOAD_URL.TrimEnd('/')
    } elseif ($env:PEERCHIRP_VERSION) {
        $base = "https://github.com/$repo/releases/download/v$($env:PEERCHIRP_VERSION.TrimStart('v'))"
    } else {
        $base = "https://github.com/$repo/releases/latest/download"
    }
    $archive = "peerchirp_windows_$arch.zip"
    $tmp = Join-Path ([IO.Path]::GetTempPath()) ("peerchirp-install-" + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        Write-Host "Downloading PeerChirp for windows/$arch..."
        Invoke-WebRequest -UseBasicParsing -Uri "$base/$archive" -OutFile (Join-Path $tmp $archive)
        Invoke-WebRequest -UseBasicParsing -Uri "$base/checksums.txt" -OutFile (Join-Path $tmp 'checksums.txt')
        $expected = $null
        foreach ($line in Get-Content (Join-Path $tmp 'checksums.txt')) {
            $parts = $line -split '\s+', 2
            if ($parts.Count -eq 2 -and $parts[1].TrimStart('*') -eq $archive) { $expected = $parts[0] }
        }
        if (-not $expected) { throw "checksums.txt has no entry for $archive." }
        $actual = (Get-FileHash -Algorithm SHA256 -Path (Join-Path $tmp $archive)).Hash
        if ($actual -ne $expected) { throw 'The download does not match its published SHA-256 checksum.' }

        Expand-Archive -Path (Join-Path $tmp $archive) -DestinationPath (Join-Path $tmp 'x')
        $bin = Get-ChildItem -Path (Join-Path $tmp 'x') -Recurse -Filter 'peerchirp.exe' | Select-Object -First 1
        if (-not $bin) { throw 'The archive does not contain peerchirp.exe.' }

        $dir = $env:PEERCHIRP_INSTALL_DIR
        if (-not $dir) { $dir = Join-Path $env:LOCALAPPDATA 'Programs\PeerChirp' }
        New-Item -ItemType Directory -Force -Path $dir | Out-Null
        $exe = Join-Path $dir 'peerchirp.exe'
        # An earlier version may be running: stop its daemon (setup starts the
        # new one). Agent sessions can still hold peerchirp.exe open, and Windows
        # lets a file in use be renamed but not replaced, so move it aside.
        if (Test-Path $exe) {
            try { & $exe stop *> $null } catch { }
            try {
                $aside = Move-PeerChirpAside $exe
                Copy-Item $bin.FullName $exe
            } catch {
                # Put the earlier version back and leave it running as it was.
                if (-not (Test-Path $exe) -and $aside) { Move-Item $aside $exe -ErrorAction SilentlyContinue }
                try { & $exe start *> $null } catch { }
                throw
            }
            Remove-Item $aside -Force -ErrorAction SilentlyContinue
        } else {
            Copy-Item $bin.FullName $exe
        }
        $launcher = Join-Path $bin.DirectoryName 'peerchirpw.exe'
        if (Test-Path $launcher) {
            $w = Join-Path $dir 'peerchirpw.exe'
            $wAside = Move-PeerChirpAside $w
            Copy-Item $launcher $w
            if ($wAside) { Remove-Item $wAside -Force -ErrorAction SilentlyContinue }
        }
        Write-Host "Installed $(& $exe version) to $exe"

        if ($env:PEERCHIRP_NO_MODIFY_PATH -ne '1') {
            if (Add-PeerChirpToUserPath -Dir $dir) {
                Publish-PeerChirpEnvironment
                Write-Host "Added $dir to your user PATH. New terminals can run ``peerchirp`` by name."
            }
        } else {
            Write-Host "Add $dir to your PATH to run ``peerchirp`` by name."
        }
        if (($env:Path -split ';') -notcontains $dir) { $env:Path = "$env:Path;$dir" }

        if ($env:PEERCHIRP_NO_SETUP -eq '1') {
            Write-Host 'Run `peerchirp setup` to install the plugin into your agents.'
            return
        }
        Write-Host ''
        & $exe setup
        if ($LASTEXITCODE -ne 0) { throw 'peerchirp setup did not finish; see above, then run `peerchirp setup` again.' }
    } finally {
        Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
    }
}

if ($env:PEERCHIRP_INSTALLER_NO_RUN -ne '1') { Install-PeerChirp }
