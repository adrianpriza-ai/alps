<div align="center">
  <img src="https://adrianpriza-ai.github.io/alps/alps.png" alt="ALPS" style="width:100%;max-width:800px"/>

  # ALPS
  **Advanced Linux Package System**

  *The customizable package manager frontend (Linux, macOS, Termux, WSL)*

  [![Release](https://img.shields.io/github/v/release/adrianpriza-ai/alps?include_prereleases&style=flat-square&logo=git&logoColor=white&label=release)](https://github.com/adrianpriza-ai/alps/releases)
  [![License](https://img.shields.io/github/license/adrianpriza-ai/alps?style=flat-square&logo=opensourceinitiative&logoColor=white)](LICENSE)
  [![Go](https://img.shields.io/badge/Go-1.25.13%2B-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev)
  [![Build](https://img.shields.io/github/actions/workflow/status/adrianpriza-ai/alps/build.yml?style=flat-square&logo=github&label=build)](https://github.com/adrianpriza-ai/alps/actions/workflows/build.yml)
  
</div>

---

ALPS is a Go-based frontend for `apt`, `apt-get`, `dnf`, `pacman`, `zypper`, and `apk`, plus AUR, Snap, Flatpak, Winget, Scoop, and a custom script repo called alps-more. One command interface across Linux, macOS, Termux on Android, and WSL on Windows.

## Features

| Feature | Description |
|-|-|
| **Multi-distro** | Auto-detects `apt`, `apt-get`, `dnf`, `pacman`, `zypper`, or `apk` |
| **Termux support** | Full support on Android: no sudo, native `$PREFIX` paths |
| **macOS support** | Full support with Homebrew integration; macOS-specific paths and behaviors |
| **WSL support** | Works on WSL; alps-more entries can target `os = wsl` |
| **Built-in AUR** | Full recursive dep resolution, PKGBUILD review, yay/paru fallback |
| **Extra packages** | Snap, Flatpak, Winget, and Scoop with the same command shape across all four |
| **Local and URL installs** | `alps install <file>` installs `.deb`, `.rpm`, Arch `pkg.tar.*`, Alpine `.apk`, Android `.apk`, macOS `.app`/`.pkg`/`.dmg`; `alps install <https-url>` downloads the file first |
| **Safe downloads** | HTTPS verifies the server certificate against the system CA store; plain HTTP gives a warning |
| **alps-more** | Cross-distro script repo with version tracking, mirror failover, and remote installs from 17 git forges: GitHub, GitLab, Codeberg, Gitea, Gitee, GitCode, AtomGit, CNB (cnb.cool), Hugging Face, SourceHut, Savannah, kernel.org, SourceForge, Freedesktop, Pagure, Salsa, and more |
| **Security** | HTTPS downloads with CA certificate checks (plain HTTP package URLs show a warning), SHA-256 verification, signed APT repositories, response size limits (10MB manifests, 10MB scripts, 100MB downloads, per-file `{SIZE}` caps) |
| **Customizable** | Colors, symbols, header, aliases, all via the config file |
| **Completion** | fish, bash, zsh; distro-aware, with an AUR name cache and live package completion |
| **Build isolation** | Per-package build directories (`~/.cache/alps/more/<pkg>/`) |

## Installation

### One-line install

#### Curl

```bash
curl -fsSL https://alps-project.pages.dev/install.sh | sh
```

#### Wget

```bash
wget -qO- https://alps-project.pages.dev/install.sh | sh
```

Auto-detects Termux, Debian/Ubuntu (.deb), Arch Linux (PKGBUILD), Alpine Linux (APKBUILD) or generic Linux (binary). Safe to re-run for upgrades.

Piping a script straight into a root shell trusts the serving CDN completely. Prefer the two-step variant, which lets you read (or checksum) the script before running it:

```bash
curl -fsSL https://alps-project.pages.dev/install.sh -o /tmp/alps-install.sh
sh /tmp/alps-install.sh   # inspect the file first if you want to know exactly what runs
```

When installing the APT repository keyring, verify its fingerprint against the key checked into [`packaging/alps-archive-keyring.asc`](packaging/alps-archive-keyring.asc) before trusting it:

```bash
sudo curl -fsSL https://adrianpriza-ai.github.io/alps-apt/alps-archive-keyring.gpg -o /usr/share/keyrings/alps-archive-keyring.gpg
gpg --show-keys /usr/share/keyrings/alps-archive-keyring.gpg
```

### From source

```bash
git clone https://github.com/adrianpriza-ai/alps
cd alps && make install
```

Requires Go 1.25.13+

### Pre-built binaries

Download `alps-linux-amd64`, `alps-linux-arm64`, or `alps-linux-armv7` from [Releases](https://github.com/adrianpriza-ai/alps/releases).

### Shell Completion

#### Fish
```fish
mkdir -p ~/.config/fish/completions
alps completion fish > ~/.config/fish/completions/alps.fish

```

#### Bash

```bash
# Linux
sudo mkdir -p /usr/share/bash-completion/completions
alps completion bash | sudo tee /usr/share/bash-completion/completions/alps > /dev/null

# macOS
mkdir -p $(brew --prefix)/etc/bash_completion.d
alps completion bash > $(brew --prefix)/etc/bash_completion.d/alps

```

#### Zsh

```zsh
# Linux
alps completion zsh | sudo tee "${fpath[1]}/_alps" > /dev/null

# macOS
mkdir -p $(brew --prefix)/share/zsh/site-functions
alps completion zsh > $(brew --prefix)/share/zsh/site-functions/_alps

```

> **Note:** For Zsh, run `autoload -U compinit && compinit` in your shell (or add it to `~/.zshrc`) to enable completions.

Completion is environment-aware: AUR subcommands only appear on Arch, snap only on Debian/Ubuntu, neither on Termux. Tab-completing `alps aur install` draws from a local AUR name cache populated by every search. `alps more install [TAB]` completes live from the alps-more cache.

## Self-update

```bash
alps self-update --check   # check whether a newer release exists
alps self-update           # download, verify and replace the binary in place
```

`self-update` asks GitHub for the latest release, checks the release `SHA256SUMS` asset, and updates alps in the way it was installed:

- **Package manager installs** (apt/dpkg, Termux pkg, dnf/yum/zypper, Homebrew, snap, flatpak): it runs the package manager update, so the package database, version record and package files stay correct.
- **pacman and apk installs**: the installer builds the `alps-pm` package from `PKGBUILD` or `APKBUILD`. `self-update` downloads that build file over HTTPS from the official site, checks that its version matches the new release and that its binary checksum matches the release `SHA256SUMS`, then rebuilds and installs the package with `makepkg` or `abuild`. If the build file does not match the release yet, `self-update` stops with an error instead of changing the binary behind the package manager.
- **Direct binary installs**: it downloads the asset for your OS and CPU, verifies its SHA-256 against `SHA256SUMS`, replaces the running binary, and refreshes the `alps`/`alps-pm` symlink and shell completions for the installed shells.

All downloads are HTTPS-only and redirects to plain HTTP are refused. If a system directory is not writable, alps asks for privilege escalation. With `--check`, it only checks for an update and shows the update path.

## Global Flags

| Flag | Description | Supported Subsystems |
|-|-|-|
| `-n, --dry-run` | Preview actions without making changes | All (more, aur, extra, apt, pacman, dnf, zypper, apk) |
| `-y, --noconfirm` | Skip confirmation prompts | Main package managers only (apt, pacman, dnf, zypper, apk) |

**Important**: `-y` is **intentionally not supported** for secondary package managers (`aur`, `more`, `extra`) and fallback paths. Those operations always require explicit confirmation.

## Usage

```
alps <command> [args]
```

| Command | Description |
|-|-|
| `install <pkg\|file\|url>` | Install from repo, a local package file, or a URL |
| `remove <pkg>` | Remove package |
| `purge <pkg>` | Remove package and config/data |
| `search <query>` | Search repo + AUR simultaneously (AUR only for Arch Linux) |
| `show <pkg>` | Show package information |
| `list` | List installed packages |
| `update` | Update package database |
| `upgrade` | Upgrade system + AUR packages |
| `full-upgrade` | Sync repos and upgrade all packages |
| `autoremove` | Remove orphaned dependencies |
| `autoclean` | Clean package cache |
| `clean` | Clean all cached packages |
| `more <subcommand>` | Manage alps-more packages |
| `aur <subcommand>` | AUR management (Arch only) |
| `snap/flatpak/winget/scoop <subcommand>` | Manage that package manager directly |
| `completion <shell>` | Generate shell completion |
| `config-show` | Show active config and paths |
| `aliases` | Show active aliases |
| `self-update [--check]` | Update alps (binary, package files, or package manager package) to the latest release |
| `version` | Show version |
| `help` | Show help |

Unknown commands error out instead of being passed silently to the backend.

## Default Aliases

**Top-level:**

| Alias | Command | Alias | Command |
|-|-|-|-|
| `ins` | install | `se` | search |
| `rm` | remove | `sh` | show |
| `pu` | purge | `ls` | list |
| `up` | update | `au` | autoremove |
| `ug` | upgrade | `ac` | autoclean |
| `fug` | full-upgrade | `cl` | clean |
| `fp` | flatpak | `sk` | snap |
| `wg` | winget | `sc` | scoop |
| `repo` | more | | |

**Subcommand-only** (work inside any subsystem that has a matching subcommand):

| Alias | Command | Context |
|-|-|-|
| `bl` | build-local | aur only |
| `fa` | fetch-abs | aur only |
| `abs` | fetch-abs | aur only |

```bash
alps fp ins firefox       # flatpak install firefox
alps sk ins firefox       # snap install firefox
alps aur se neovim-git    # aur search neovim-git
alps more ins ollama      # alps-more install ollama
alps aur bl ./mypkg       # aur build-local ./mypkg
```

**Arch Linux Specific**: Run `alps aliases` on Arch to see specialized AUR subcommand aliases.

## Configuration

| Path | Scope |
|-|-|
| `/etc/alps/config` | Global |
| `~/.config/alps/config` | Per-user (overrides global) |

Config format:

```ini
# Colors
color_primary = "\e[36m"    # cyan
color_success = "\e[32m"    # green
color_warning = "\e[33m"    # yellow
color_error   = "\e[31m"    # red
color_info    = "\e[34m"    # blue
color_dim     = "\e[2;37m"  # dim white
color_bold    = "\e[1m"     # bold
color_reset   = "\e[0m"     # reset

# Symbols
sym_ok   = "✓"
sym_err  = "✗"
sym_warn = "⚠"
sym_info = "◆"
sym_arrow = "→"
sym_bullet = "•"

# Header
show_header  = true
header_text  = "ALPS"     # title text shown by the default header
title_style  = "default"   # or "custom"
title_line1  = "\e[1;97m  ╔═════════════╗"
title_line2  = "\e[1;97m  ║ ALPS  /\/\/ ║"
title_line3  = "\e[1;97m  ╚═════════════╝"

# Aliases
alias_i   = "install"
alias_-S  = "install"
alias_-R  = "remove"

# AUR
aur_require_gpg = false  # missing .sig on an AUR package becomes a hard error
```

## AUR (Arch Linux)

`alps install <pkg>` on Arch tries `pacman -S` first, then falls through to AUR automatically. Uses `yay` or `paru` if available (paru preferred), otherwise the built-in makepkg path.

### Requirements

```bash
sudo pacman -S --needed git base-devel
```

### Built-in AUR features

| Area | What it does |
|-|-|
| RPC search/info | `Search`, `SearchNarrow`, `Info`, `InfoBatch`, `Exists` — all with retry, backoff, jitter |
| Install pipeline | Dependency resolution → build plan → `makepkg -si` or delegate to yay/paru |
| VCS update detection | Probes upstream repos (`git ls-remote`, `svn info`, `hg identify`) for `-git`/`-svn`/`-hg` packages instead of comparing frozen RPC versions |
| Security | GPG signature verification when a signature is present (`aur_require_gpg` makes a missing `.sig` a hard error), env var sanitization for `makepkg`, privilege dropping when run as root, AUR remote URL verification |
| PKGBUILD review | Interactive diff on upgrades, summary of important fields, optional editor/terminal view before building; the build aborts if the checkout moved after review |
| Local builds | `BuildLocal` from a user-supplied PKGBUILD directory |
| ABS fetching | `FetchABS` via `asp` or Arch GitLab fallback |
| Cache management | Build cache at `~/.cache/alps/aur/`, reuse by name+version match with `pacman -Qkp` integrity check |
| Conflict detection | Pre-build conflict check against installed packages |
| Split packages | Handles `pkgbase` split packages (matches by name, provides, or `PackageBase`; cached-build reuse installs the full archive set, not just one) |
| Ignore rules | `IgnorePkg` and `IgnoreGroup` (expanded via `pacman -Qg`) are filtered out of upgrade checks |
| Pacman helpers | `pkgInstalled`, `inPacmanRepo`, `unsatisfiedDeps`, `GetInstalledAUR`, `ReadPacmanConf` |
| Orphan detection | Cross-references `pacman -Qtdq` with `-Qm` to find AUR orphans |
| Validation | Package name regex, path traversal check in cache dirs |
| Safety checks | `editorIsSafe` rejects shell metacharacters, PKGBUILD review prompt, `--noconfirm` never passed to helper |

Also handles provider selection (unknown dep presents up to 5 candidates), uses `pacman -T` for virtual packages and provides handling, and offers makedep cleanup once at the end.

```bash
alps aur install <pkg>          # install with full dep resolution
alps aur search <query>         # multi-word narrowing search
alps aur info <pkg>             # show package info from AUR RPC
alps aur clone <pkg>            # clone AUR repo to cache
alps aur list                   # list installed AUR packages
alps aur orphans                # list AUR packages with no dependents
alps aur remove <pkg>           # remove via pacman -R
alps aur clean                  # remove build cache (~/.cache/alps/aur/)
alps aur build-local [dir]      # build from a local PKGBUILD directory
alps aur fetch-abs <pkg>        # fetch official PKGBUILD (asp or Arch GitLab)
```

## Extra Packages (Snap, Flatpak, Winget, Scoop)

```bash
alps snap install <pkg>     # Snap (Ubuntu/Debian)
alps flatpak install <pkg>  # Flatpak
alps winget install <pkg>   # Winget (WSL)
alps scoop install <pkg>    # Scoop (WSL)
```

Each backend supports `install`, `remove`, `purge`, `search`, `show`, `list`, `update`, and `upgrade`; snap and flatpak also support `autoremove`/`clean` where the manager allows it.

Snap is available on Debian/Ubuntu and offered as a fallback when apt can't find a package. Winget and Scoop are available on WSL.

## Local and URL Installs

```bash
alps install ./app.deb            # Debian/Ubuntu package
alps install ./app.rpm            # Fedora/openSUSE/RHEL package
alps install ./app.pkg.tar.zst    # Arch package
alps install ./app.apk            # Android APK on Android/Termux, Alpine package on Alpine
alps install ./MyApp.app          # macOS app bundle
alps install ./MyApp.pkg          # macOS installer package
alps install ./MyApp.dmg          # macOS disk image
alps install https://example.com/app.deb
```

For URLs, alps downloads the file to a temporary directory and installs it by extension. HTTPS downloads verify the server certificate with the system CA store and check the host name. This is not a full browser security model. Plain `http://` URLs are rejected because the file is not encrypted and can be changed in transit. Use `https://` URLs. Downloads are capped at 1 GB.

Android APKs use `termux-open` (opens the Android package installer), or `adb install`, or `pm install` when available. macOS `.app` bundles and `.dmg` images copy the app to `/Applications`; `.pkg` files use `installer`.

## alps-more

Cross-distro script repo for tools and applications not available in native package managers.

### Quick Start

```bash
alps more update                            # refresh cache from fastest mirror
alps more list                              # list available packages for your distro
alps more list install                      # list installed packages (alps-more + remote)
alps more list remove                       # list stale packages no longer in repo
alps more search <query>                    # search by name or description
alps more install <pkg>                     # install (preview required)
alps more install github.com/user/repo@main # install from any supported forge
alps more upgrade [pkg]                     # upgrade one or all installed packages
alps more remove <pkg>                      # remove package
alps more purge <pkg>                       # remove package and delete config/data
alps more clean                             # remove build cache (~/.cache/alps/more)
```

### Authoring Packages

See [ALPSMORE.md](ALPSMORE.md) for complete authoring documentation: package fields, command blocks, macros, placeholders, examples, and publishing instructions.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

MIT
