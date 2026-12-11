# Package Installer

```sh
install chrome
```

Package Installer uses existing catalogs to install desktop apps, command-line tools, and project dependencies. The selected package manager resolves and installs dependencies.

## Install

**macOS or Linux**

```sh
curl -fsSL https://raw.githubusercontent.com/baiehclaca/package-installer/v0.1.0/install.sh | sh
```

Open a new terminal after setup.

**Windows** in PowerShell

```powershell
irm https://raw.githubusercontent.com/baiehclaca/package-installer/v0.1.0/install.ps1 | iex
```

Both installers check the downloaded binary's SHA-256 checksum. Builds support x64 and ARM64. Manual downloads are available on [GitHub Releases](https://github.com/baiehclaca/package-installer/releases).

Put names containing spaces in quotes, such as `install "Visual Studio Code"`. To add a project dependency, run the command in the project directory. On macOS and Linux, commands such as `install -m 644 source destination` still use the system utility.

## Catalogs

| Where | Catalogs |
| --- | --- |
| macOS | Homebrew Formulae, Homebrew Casks, MacPorts |
| Windows | WinGet, Microsoft Store through WinGet, Chocolatey |
| Linux | APT, DNF, Pacman, Zypper, APK, Flatpak, Flathub, Snap, Homebrew |
| Projects | npm, PyPI, crates.io, Go modules, RubyGems, Packagist, NuGet |

The installer recognizes common app names such as `chrome` first. For other names it checks the nearest project and then searches the operating system's catalogs. It looks up live package metadata and uses exact package IDs, aliases, and app names. On Linux it can discover apps on Flathub before the remote is configured.

`install chrome` uses Homebrew Casks on macOS, WinGet or Chocolatey on Windows, and Google's DEB or RPM download where supported on Linux. On other Linux distributions, it looks for the Chrome package on Flathub.

Use a catalog prefix to select a source directly, for example `install cask:firefox` or `install npm:cross-spawn`. Project catalogs need an existing project manifest. JavaScript projects use their existing npm, pnpm, Yarn, or Bun setup.

The installer uses the package managers available on the machine. It can install Flatpak and some missing project tools through a system catalog when available. The operating system or package manager can still ask for permission. The installer reports ambiguous names and packages that it cannot find in the supported catalogs.

## Build from source

With Go 1.24 or newer:

```sh
go test ./...
go vet ./...
go build -o package-install .
```

Run `./package-install chrome` to try the local build. On Windows, use `package-install.exe` as the output name.
