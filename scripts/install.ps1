# Crewtalk installer for Windows.
#
#   irm https://github.com/Rasheek16/crewtalk/releases/latest/download/install.ps1 | iex
#
# Downloads the latest Crewtalk release for this computer, checks its SHA-256
# checksum, installs crewtalk.exe (and crewtalkw.exe, which starts it at
# sign-in without a window) into %LOCALAPPDATA%\Programs\Crewtalk, adds that
# folder to your user PATH, and runs `crewtalk setup`, which installs the
# Crewtalk plugin into every supported agent it finds (Claude Code, Codex,
# Hermes Agent: command line, editor extensions and desktop apps), makes
# Crewtalk start at sign-in, and starts it.
#
# Settings, all optional:
#   $env:CREWTALK_VERSION = '0.1.0'        install this version instead of the latest
#   $env:CREWTALK_INSTALL_DIR = '<dir>'    install crewtalk.exe here
#   $env:CREWTALK_NO_SETUP = '1'           only install crewtalk.exe; run `crewtalk setup` later
#   $env:CREWTALK_NO_MODIFY_PATH = '1'     do not change your user PATH
#   $env:CREWTALK_NO_AUTOSTART = '1'       do not start Crewtalk at sign-in
#   $env:CREWTALK_DOWNLOAD_URL = '<url>'   download from this folder instead of GitHub
#
# Everything runs inside Install-Crewtalk, called on the last line: the script
# never calls exit, which would close the window it was pasted into.

function Get-CrewtalkArch {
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
        default { throw "Crewtalk is built for 64-bit Windows on x64 and ARM64; this computer reports $arch." }
    }
}

# Add-CrewtalkToUserPath adds $Dir to the user PATH in the registry, keeping
# the value's type, so entries such as %USERPROFILE%\bin stay unexpanded.
# $SubKey exists for tests; it is Environment for real installs.
function Add-CrewtalkToUserPath {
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

# Publish-CrewtalkEnvironment tells running programs, such as Explorer, that
# the user environment changed, so new terminals see the new PATH.
function Publish-CrewtalkEnvironment {
    if (-not ('Crewtalk.NativeMethods' -as [Type])) {
        Add-Type -Namespace Crewtalk -Name NativeMethods -MemberDefinition @'
[DllImport("user32.dll", SetLastError = true, CharSet = CharSet.Auto)]
public static extern IntPtr SendMessageTimeout(IntPtr hWnd, uint Msg, UIntPtr wParam, string lParam, uint fuFlags, uint uTimeout, out UIntPtr lpdwResult);
'@
    }
    $result = [UIntPtr]::Zero
    [void][Crewtalk.NativeMethods]::SendMessageTimeout([IntPtr]0xffff, 0x1a, [UIntPtr]::Zero, 'Environment', 2, 5000, [ref]$result)
}

# Move a Crewtalk program out of the way so a new copy can take its name,
# and return where it went ($null when there was nothing to move). The
# usual place is <name>.old; when an earlier update's copy there still runs
# in an agent session, it gets a name of its own. The daemon deletes these
# leftovers once nothing runs them.
function Move-CrewtalkAside {
    param([string]$Path)
    if (-not (Test-Path $Path)) { return $null }
    $aside = "$Path.old"
    Remove-Item $aside -Force -ErrorAction SilentlyContinue
    if (Test-Path $aside) { $aside = "$Path.$([Guid]::NewGuid().ToString('N').Substring(0, 8)).old" }
    Move-Item $Path $aside
    return $aside
}

function Install-Crewtalk {
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'
    [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12

    $repo = 'Rasheek16/crewtalk'
    $arch = Get-CrewtalkArch
    if ($env:CREWTALK_DOWNLOAD_URL) {
        $base = $env:CREWTALK_DOWNLOAD_URL.TrimEnd('/')
    } elseif ($env:CREWTALK_VERSION) {
        $base = "https://github.com/$repo/releases/download/v$($env:CREWTALK_VERSION.TrimStart('v'))"
    } else {
        $base = "https://github.com/$repo/releases/latest/download"
    }
    $archive = "crewtalk_windows_$arch.zip"
    $tmp = Join-Path ([IO.Path]::GetTempPath()) ("crewtalk-install-" + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        Write-Host "Downloading Crewtalk for windows/$arch..."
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
        $bin = Get-ChildItem -Path (Join-Path $tmp 'x') -Recurse -Filter 'crewtalk.exe' | Select-Object -First 1
        if (-not $bin) { throw 'The archive does not contain crewtalk.exe.' }

        $dir = $env:CREWTALK_INSTALL_DIR
        if (-not $dir) { $dir = Join-Path $env:LOCALAPPDATA 'Programs\Crewtalk' }
        New-Item -ItemType Directory -Force -Path $dir | Out-Null
        $exe = Join-Path $dir 'crewtalk.exe'
        # An earlier version may be running: stop its daemon (setup starts the
        # new one). Agent sessions can still hold crewtalk.exe open, and Windows
        # lets a file in use be renamed but not replaced, so move it aside.
        if (Test-Path $exe) {
            try { & $exe stop *> $null } catch { }
            try {
                $aside = Move-CrewtalkAside $exe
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
        $launcher = Join-Path $bin.DirectoryName 'crewtalkw.exe'
        if (Test-Path $launcher) {
            $w = Join-Path $dir 'crewtalkw.exe'
            $wAside = Move-CrewtalkAside $w
            Copy-Item $launcher $w
            if ($wAside) { Remove-Item $wAside -Force -ErrorAction SilentlyContinue }
        }
        Write-Host "Installed $(& $exe version) to $exe"

        if ($env:CREWTALK_NO_MODIFY_PATH -ne '1') {
            if (Add-CrewtalkToUserPath -Dir $dir) {
                Publish-CrewtalkEnvironment
                Write-Host "Added $dir to your user PATH. New terminals can run ``crewtalk`` by name."
            }
        } else {
            Write-Host "Add $dir to your PATH to run ``crewtalk`` by name."
        }
        if (($env:Path -split ';') -notcontains $dir) { $env:Path = "$env:Path;$dir" }

        if ($env:CREWTALK_NO_SETUP -eq '1') {
            Write-Host 'Run `crewtalk setup` to install the plugin into your agents.'
            return
        }
        Write-Host ''
        & $exe setup
        if ($LASTEXITCODE -ne 0) { throw 'crewtalk setup did not finish; see above, then run `crewtalk setup` again.' }
    } finally {
        Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue
    }
}

if ($env:CREWTALK_INSTALLER_NO_RUN -ne '1') { Install-Crewtalk }
