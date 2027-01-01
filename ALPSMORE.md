# ALPSMORE — Package Authoring & User Guide

ALPSMORE files are INI-style metadata files for the **alps-more** cross-distro script repository.

---

## Quick Start

### Users
```bash
alps more update                       # refresh cache
alps more search <pkg>                 # search
alps more list                         # list available
alps more list install                 # list installed
alps more install <pkg>                # install (preview required)
alps more install github.com/user/repo # install from a git forge
alps more upgrade [pkg]                # upgrade
alps more remove <pkg>                 # remove
alps more purge <pkg>                  # remove + delete config
alps more clean                        # remove build cache
```

### Authors
Create `ALPSMORE` at repo root. **Minimal example:**
```ini
[my-tool]
desc = My command-line tool
version = 1.0.0
arch = x86_64, aarch64
os = linux, debian, ubuntu
deps = curl/wget  # requires curl OR wget
safety = strict  # default mode

sha256sums_begin
  {FILE} tool-{ARCH}
  {SUMS} a1b2c3d4e5f6...64-char-hash
sha256sums_end

cmd_begin
  {DOWNLOAD} https://github.com/me/tool/releases/download/v{VERSION}/tool-{ARCH}
  {EXTRACT} tool-{ARCH}
  {INSTALL_BIN} tool /usr/bin/
cmd_end

# remove_begin is optional - auto-generated from INSTALL macros
```

### Supported Hosts

`alps more install` only accepts these git forge hosts:

| Host | Platform | Install example |
|-|-|-|
| `github.com` | GitHub | `alps more install github.com/user/repo@main` |
| `codeberg.org` | Codeberg | `alps more install codeberg.org/user/repo@main` |
| `gitlab.com` | GitLab | `alps more install gitlab.com/user/repo@main` |
| `gitea.com` | Gitea | `alps more install gitea.com/user/repo@main` |
| `sr.ht` | SourceHut | `alps more install sr.ht/~user/repo@main` |
| `git.savannah.gnu.org` | GNU Savannah | `alps more install git.savannah.gnu.org/git/emacs.git@main` |
| `git.kernel.org` | kernel.org | `alps more install git.kernel.org/pub/scm/...@main` |
| `git.code.sf.net` | SourceForge | `alps more install git.code.sf.net/p/foo/bar@main` |
| `gitlab.freedesktop.org` | Freedesktop | `alps more install gitlab.freedesktop.org/mesa/mesa@main` |
| `pagure.io` | Pagure | `alps more install pagure.io/fedora-infra/clipboard.git@main` |
| `salsa.debian.org` | Salsa | `alps more install salsa.debian.org/debian/some-package@main` |
| `git.savannah.nongnu.org` | GNU Savannah | `alps more install git.savannah.nongnu.org/cgit/inkscape.git@main` |
| `gitee.com` | Gitee | `alps more install gitee.com/user/repo@main` |
| `gitcode.com` | GitCode | `alps more install gitcode.com/user/repo@main` |
| `atomgit.com` | AtomGit | `alps more install atomgit.com/user/repo@main` |
| `cnb.cool` | CNB (Cloud Native Build) | `alps more install cnb.cool/group/repo@main` |
| `huggingface.co` | Hugging Face | `alps more install huggingface.co/user/repo@main` |

Branch must always be explicit (`@main`, `@master`, `@dev`, etc.)

---

## Package Format

### Structure
```ini
[package-name]
desc = Description
author = Name
version = 1.0.0
arch = x86_64, aarch64, armv7l, i686
os = linux, debian, ubuntu, arch, fedora, alpine, termux, wsl
servers = https://my-mirror.example.com/
deps = curl/wget, git  # requires curl OR wget, and git
safety = strict  # strict (default) or free

# Checksums for {DOWNLOAD}/{BASH_RUN}: sha256sums_begin block (recommended)
# or a single sha256sums = line. See "SHA-256 Checksums".
sha256sums_begin
  {FILE} file1.tar.gz
  {SUMS} a1b2c3d4e5f6...64-char-hash
  {FILE} install.sh
  {SUMS} another64charhash...
sha256sums_end

cmd_begin
  # install commands
cmd_end

upgrade_begin
  # upgrade commands (falls back to cmd_begin if omitted)
upgrade_end

remove_begin
  # uninstall commands (optional - auto-generated from macros)
remove_end

purge_begin
  # uninstall + clean config/data
purge_end
```

### Required Fields
| Field | Values |
|-|-|
| `[name]` | Package name (header) |
| `arch` | `x86_64`, `aarch64`, `armv7l`, `i686` |
| `os` | `linux`, `debian`, `ubuntu`, `arch`, `fedora`, `alpine`, `termux`, `wsl`, `macos`, `darwin` |
| `cmd_begin`/`cmd_end` | Install commands (required) |
| `remove_begin`/`remove_end` | Required in free mode, optional in strict mode (auto-generated) |

### Optional Fields
| Field | Values | Description |
|-|-|-|
| `safety` | `strict`, `free` | Safety mode (default: `strict`) |
| `desc` | Text | Package description |
| `author` | Text | Package author/maintainer |
| `version` | Semantic version | Version string for upgrades |
| `servers` | URLs | Mirror servers for `{BASH_RUN}` |
| `deps` | Binary names with `/` for OR | Required system dependencies (e.g., `curl/wget, git`) |
| `sha256sums` | 64-char hex hashes | SHA-256 checksums for downloads. Use the `sha256sums_begin` block (recommended) or a `sha256sums` line with `filename=hash` pairs, pasted `hash  filename` output, or the legacy comma-separated positional list |
| `upgrade_begin`/`upgrade_end` | Commands | Custom upgrade commands |
| `purge_begin`/`purge_end` | Commands | Config/data cleanup commands |

---

## Dependency OR Syntax

The `deps` field supports an OR operator using `/` to specify alternative dependencies.

**Syntax:**
- `deps = curl, git`: both curl and git required
- `deps = curl/wget, git`: curl or wget (at least one), plus git
- `deps = curl/wget, git/svn`: one of curl/wget, and one of git/svn

**Validation:**
- Comma-separated groups are AND'd together
- Within a group, `/`-separated alternatives are OR'd together
- At least one alternative from each OR group must be present
- Existing comma-only syntax continues to work

**Examples:**
```ini
# Simple AND
deps = curl, git

# OR for download tools
deps = curl/wget

# Mixed AND/OR
deps = curl/wget, git

# Multiple OR groups
deps = curl/wget, git/svn, make
```

---

## Platform Support

### macOS Support

Use `os = macos` or `os = darwin` — both match on macOS systems.

- Build directory: `~/.cache/alps/more/<package>/`
- State directory: `~/Library/Application Support/alps`
- Cache directory: `~/Library/Caches/alps/more`
- Respects `HOMEBREW_PREFIX` if set; otherwise defaults to `/usr/local`
- Systemd service macros and user management macros are no-ops
- Fakeroot is skipped (not available on macOS)

**Example macOS Entry:**
```ini
[mytool]
version = 1.0.0
desc = My tool for macOS
os = macos
arch = x86_64, arm64

cmd_begin
  {DOWNLOAD} https://example.com/mytool-{ARCH}.tar.gz
  {EXTRACT} mytool-{ARCH}.tar.gz
  {INSTALL_BIN} mytool
cmd_end
```

---

## Safety Modes

### Strict Mode (Default)
- Uses structured helper macros for file operations
- Validates commands for dangerous patterns
- Uses `fakeroot` during build if available
- Defers `{INSTALL_*}` and `{SYMLINK}` until after the build completes
- Auto-generates remove commands from macros, so no manual `remove_begin` is needed
- Strips `sudo`/`doas`/`pkexec`/`su -c` prefixes from install and upgrade commands (including after `&&`, `||`, `;`, `|`), plus their common flags — alps handles escalation itself, so don't write it into commands
- Recommended for most packages

### Free Mode
- Allows manual scripts and full control; no command validation
- Does not use fakeroot; direct access only
- File operations execute immediately
- Requires manual `remove_begin`/`remove_end` blocks
- Downloads without `sha256sums` are allowed; install prompt warns of reduced safety
- `sudo` prefixes are kept as written (only strict-mode installs/upgrades strip them)

---

## Variables & Macros

### Placeholders (expanded before execution)
| Placeholder | Example | Description |
|-|-|-|
| `{ARCH}` | `x86_64` | Normalized architecture |
| `{OS}` | `linux` | Operating system (`runtime.GOOS`) |
| `{DISTRO}` | `ubuntu` | Linux distribution ID from `/etc/os-release` |
| `{VERSION}` | `1.0.0` | Package version from entry definition |
| `{PKG_DIR}` | `~/.cache/alps/more/myapp/` | Build directory path for the package (same on all platforms) |
| `{SERVER}` | `https://mirror.example.com/` | Resolved mirror base URL |
| `{PKGNAME}` | `myapp` | Package name |
| `{DISVER}` | `22.04` | Distro version |

### Build Phase Macros (build_env)

Execute during the build phase, before installation. In strict mode, these run under `fakeroot` for safe file operations.

| Macro | Syntax | Behavior |
|-|-|-|
| `{DOWNLOAD}` | `{DOWNLOAD} URL [FILE]` | Download file to build directory using Go's HTTP client (100MB default limit, per-file `{SIZE}` cap; the digest comes from the entry's checksum declarations, matched by destination filename) |
| `{BASH_RUN}` | `{BASH_RUN} URL [args]` | Download and execute shell script via `bash` (10MB limit; digest matched by destination filename) |
| `{SH}` | `{SH} PATH` | Execute script with `bash` (or `sh` as fallback) |
| `{EXTRACT}` | `{EXTRACT} ARCHIVE` | Extract archive (`.tar.gz`, `.tar.xz`, `.tar.bz2`, `.zip`) |

### Installation Phase Macros (after_env)

Execute after the build phase completes, using `sudo` for real system access (skipped on Termux). All paths are tracked for automatic uninstall.

| Macro | Syntax | Behavior |
|-|-|-|
| `{INSTALL_BIN}` | `{INSTALL_BIN} SOURCE [DEST]` | Install binary to `/usr/bin/` or DEST (755) |
| `{INSTALL_LIB}` | `{INSTALL_LIB} SOURCE [DEST]` | Install library to `/usr/lib/` or DEST (644) |
| `{INSTALL_CONF}` | `{INSTALL_CONF} SOURCE [DEST]` | Install config to `/etc/` or DEST (644) |
| `{INSTALL_MAN}` | `{INSTALL_MAN} SOURCE [DEST]` | Install man page to `/usr/share/man/man1/` or DEST, gzipped |
| `{INSTALL_SERVICE}` | `{INSTALL_SERVICE} SOURCE [DEST]` | Install systemd service to `/etc/systemd/system/` or DEST |
| `{INSTALL_DIR}` | `{INSTALL_DIR} DIRECTORY` | Create directory (755) |
| `{SYMLINK}` | `{SYMLINK} TARGET LINK_NAME` | Create symbolic link |
| `{ENABLE_SERVICE}` | `{ENABLE_SERVICE} SERVICE` | Enable systemd service (`systemctl enable`) |
| `{DISABLE_SERVICE}` | `{DISABLE_SERVICE} SERVICE` | Disable systemd service (`systemctl disable`) |
| `{START_SERVICE}` | `{START_SERVICE} SERVICE` | Start systemd service (`systemctl start`) |
| `{STOP_SERVICE}` | `{STOP_SERVICE} SERVICE` | Stop systemd service (`systemctl stop`) |
| `{RESTART_SERVICE}` | `{RESTART_SERVICE} SERVICE` | Restart systemd service (`systemctl restart`) |
| `{CREATE_USER}` | `{CREATE_USER} USERNAME` | Create system user (`useradd -r -s /bin/false`) |
| `{REMOVE_USER}` | `{REMOVE_USER} USERNAME` | Remove system user (`userdel`) |

**Notes:**
- A `DEST` that is a bare filename (no `/`, not absolute) is created inside the macro's default directory: `{INSTALL_BIN} tool renamed-tool` installs to `/usr/bin/renamed-tool`.
- Service/user macros are no-ops on Termux (no systemd/useradd).
- `{CURL_RUN}` is deprecated; use `{BASH_RUN}` instead.


## SHA-256 Checksums

ALPSMORE checksums come in a block format, two other named forms, plus the
legacy positional list. The named forms match each `{DOWNLOAD}` and
`{BASH_RUN}` by **destination filename**, so declaration order never matters.
Add, remove, or reorder downloads without touching the checksum block.

### Named: block format (recommended)

The block format uses `{FILE}` and `{SUMS}` macros inside a `sha256sums_begin`/`sha256sums_end` block. This is the recommended style for new packages: each file gets its own declaration, filenames with spaces can be quoted, and the order doesn't matter.

Each `{FILE}` must be followed by its `{SUMS}` line before the next `{FILE}`
or `sha256sums_end`; an orphan of either is a parse error. Declaring the
same filename twice is a parse error (the digest map rejects duplicates), as
is leaving the block unclosed or mixing it with any other checksum style in
the same entry.

```ini
[package-name]
sha256sums_begin
  {FILE} file1.tar.gz
  {SUMS} a1b2c3d4e5f6...64-char-hash
  {FILE} install.sh
  {SUMS} another64charhash...
sha256sums_end

cmd_begin
  {DOWNLOAD} https://example.com/file1.tar.gz
  {DOWNLOAD} https://example.com/download?ver=2 file2.tar.gz
  {BASH_RUN} https://example.com/install.sh
cmd_end
```

Quoted filenames (for files with spaces or special characters):
```ini
sha256sums_begin
  {FILE} "name with spaces.tar.gz"
  {SUMS} a1b2c3d4e5f6...64-char-hash
sha256sums_end
```

#### Per-file download cap (`{SIZE}`)

`{SIZE}` is an optional macro that applies a download cap to the file being
declared. It may appear right after the `{FILE}` or after its `{SUMS}` line:

```ini
sha256sums_begin
  {FILE} small-cli.tar.gz
  {SUMS} a1b2c3d4e5f6...64-char-hash
  {SIZE} 50          # cap this one at 50 MB (tighter than the default)
  {FILE} sdk.tar.gz
  {SIZE} unl          # explicit unlimited override (logged at fetch time)
  {SUMS} 0123ab...64-char-hash
sha256sums_end
```

Rules:

- **No `{SIZE}`** → the file inherits the global default cap (100 MB).
- **`{SIZE} <n>` / `{SIZE} <n>m`** → MB cap (`<n>` may be fractional, e.g. `0.5` = 0.5 MB).
- **`{SIZE} <n>g`** → GB cap (e.g. `0.05g` ≈ 50 MB).
- **`{SIZE} unl` / `{SIZE} unlimited`** → no cap for this file. Alps prints a
  warning when such a download happens.
- A positive cap must be **> 0** and **≤ 100 MB**. A per-file cap can only
  tighten the default, never widen it. Values above the default (e.g. `2g`)
  are parse errors; raise the global default instead of per-package caps.
- Sizes use binary units (1 MB = 1024² bytes, 1 GB = 1024³ bytes).

### Named: `filename=hash` pairs (older syntax)
```ini
[package-name]
sha256sums = file1.tar.gz=a1b2c3d4e5f6...64-char-hash, install.sh=another64charhash...

cmd_begin
  {DOWNLOAD} https://example.com/file1.tar.gz
  {DOWNLOAD} https://example.com/download?ver=2 file2.tar.gz
  {BASH_RUN} https://example.com/install.sh
cmd_end
```

### Named: pasted `sha256sum` output (older syntax)

The output of `sha256sum` can be pasted verbatim below a bare `sha256sums =`
line. One `hash  filename` pair per line:
```ini
[package-name]
sha256sums =
  a1b2c3d4e5f6...64-char-hash  file1.tar.gz
  another64charhash...  install.sh
```

The binary form (`sha256sum -b`, `hash *filename`) is accepted too: the `*`
marker is stripped from the filename. Pasted lines are taken verbatim, so remove
any trailing `# ...` comment before pasting — comments are only stripped from
metadata values and from `{FILE}`/`{SUMS}`/`{SIZE}` block lines.

### How matching works

`{DOWNLOAD} URL [FILE]` is matched by the destination filename: the `FILE`
argument if given, otherwise the URL's basename. `{BASH_RUN} URL` is matched by
the URL's basename (which is also the saved script name). If a URL has query
parameters, give it an explicit `FILE` argument and match that name.

Checksum names are **basenames**. Placeholders are expanded in a declared name
before matching, so `{FILE} tool-{ARCH}` matches a download to `tool-x86_64`.
Use only placeholders that are known at validation time; `{PKG_DIR}` and
`{SERVER}` are not yet resolved when checksum names are expanded and must not
appear in a `{FILE}` or `sha256sums` name.

Strict mode (default) requires checksums: any `{DOWNLOAD}` or `{BASH_RUN}`
whose filename has no matching entry is rejected before anything is fetched. A
digest mismatch fails the installation. Free mode allows downloads without
checksums but shows a reduced-safety warning on install.Validation warns if a strict-mode entry declares a named checksum whose filename never matches any `{DOWNLOAD}` or `{BASH_RUN}` in its install, upgrade, remove or purge commands: usually a stale entry left after editing, or a typo in the filename mapping.

### Legacy positional format

`sha256sums = a1b2c3d4..., c3d4e5f6...` is a comma-separated list of bare
hashes consumed in order by each download (first hash for the first download,
second for the second, and so on). Still fully supported; prefer the named
forms for new packages. Mixing styles in one entry is rejected.

### One declaration style per entry

Each entry must use exactly one checksum declaration style:
- Block format (`sha256sums_begin`/`sha256sums_end`), OR
- Named pairs (`filename=hash`), OR
- Pasted `sha256sum` output, OR
- Legacy positional list

Mixing styles in one entry is a parse error. This keeps manifests predictable and prevents typos from silently weakening verification.

**Size limits:**
- `{DOWNLOAD}`: 100 MB by default; a per-file `{SIZE}` cap in the checksum
  block can tighten it, or `{SIZE} unl` can lift it for files that genuinely
  need more (an SDK, a game engine)
- `{BASH_RUN}`: 10 MB (bash scripts should never be large)
- Manifest downloads: 10 MB

### Generating Checksums
```bash
# Generate SHA-256 checksums for your files
sha256sum file1.tar.gz file2.tar.gz install.sh
# Output:
# a1b2c3d4e5f6...  file1.tar.gz
# another64charhash...  file2.tar.gz
# yetanotherhash...  install.sh
```

Paste that output directly below `sha256sums =`; the pairs match by filename,
so order does not matter. (To use the one-line `filename=hash` form instead,
join the same pairs with commas.)

Digest case does not matter: uppercase or mixed-case hashes are normalized to
lowercase when the manifest is parsed.

---

## Complete Examples

### Example 1: BASH_RUN with SHA-256 Verification

```ini
[secure-tool]
desc = Tool with remote script installation
version = 1.0.0
arch = x86_64, aarch64
os = linux
safety = strict
sha256sums_begin
  {FILE} install.sh
  {SUMS} a1b2c3d4e5f6789012345678901234567890abcdef1234567890abcdef12345678
sha256sums_end

cmd_begin
  {BASH_RUN} https://example.com/install.sh
cmd_end
```

**SHA-256 Digest Generation:**
```bash
# Generate SHA-256 digest for your script
sha256sum install.sh
# Output: a1b2c3d4e5f6789012345678901234567890abcdef1234567890abcdef12345678  install.sh
# Declare it in the checksum block under the script's filename
```

### Example 2: Multiple Downloads with SHA-256 Verification

```ini
[multi-download-tool]
desc = Tool with multiple file downloads
version = 1.0.0
arch = x86_64, aarch64
os = linux
safety = strict
sha256sums_begin
  {FILE} file1.tar.gz
  {SUMS} a1b2c3d4e5f6...64-char-hash
  {FILE} file2.tar.gz
  {SUMS} another64charhash...
  {FILE} install.sh
  {SUMS} yetanother64charhash...
sha256sums_end

cmd_begin
  {DOWNLOAD} https://example.com/file1.tar.gz
  {DOWNLOAD} https://example.com/file2.tar.gz
  {BASH_RUN} https://example.com/install.sh
cmd_end
```

### Example 3: Strict Mode (Recommended)
```ini
[myapp]
desc = My command-line application
version = 2.0.0
arch = x86_64, aarch64
os = linux, debian, ubuntu, arch
safety = strict  # no sudo

cmd_begin
  # Download and extract (run during build with fakeroot)
  {DOWNLOAD} https://example.com/myapp-{VERSION}-{ARCH}.tar.gz
  {EXTRACT} myapp-{VERSION}-{ARCH}.tar.gz
  cd myapp-{VERSION}
  
  # Build (runs during build with fakeroot)
  make
  
  # File operations (deferred - run after build without fakeroot)
  {INSTALL_BIN} myapp /usr/bin/
  {INSTALL_CONF} myapp.conf /etc/myapp/
  {INSTALL_MAN} myapp.1 /usr/share/man/man1/
  {INSTALL_DIR} /var/lib/myapp
  {SYMLINK} /usr/bin/myapp /usr/local/bin/myapp
  
  # Service and user management (run during build)
  {INSTALL_SERVICE} myapp.service /etc/systemd/system/
  {CREATE_USER} myappuser
  {ENABLE_SERVICE} myapp.service
  {START_SERVICE} myapp.service
cmd_end

# No remove_begin needed - auto-generated from INSTALL macros
# Remove will: stop/disable service, remove user, delete tracked files
```

### Example 4: Free Mode
```ini
[complex-app]
desc = Complex application with custom install script
version = 3.0.0
arch = x86_64
os = linux
safety = free  # full control

cmd_begin
  {DOWNLOAD} https://example.com/app.tar.gz
  {EXTRACT} app.tar.gz
  ./configure --prefix=/usr
  make
  make install
  {INSTALL_DIR} /var/lib/app
  {CREATE_USER} appuser
cmd_end

remove_begin
  make uninstall | true
  {REMOVE_USER} appuser
  rm -rf /var/lib/app
remove_end
```

**Removal privileges:** commands in `remove_begin`/`purge_begin` always run in the
privileged pass (`sudo`/`doas`/`pkexec` on Linux; none on Termux, which owns its
prefix), regardless of safety mode — they act on installed system files. Don't
write a `sudo` prefix in these blocks; alps escalates for you.

---

## Automatic Owned Items Tracking

When using structured macros (`{INSTALL_BIN}`, `{INSTALL_LIB}`, etc.), ALPS writes installed files and directories to `installed.json`, enabling automatic removal without manual `remove_begin` blocks.

### Benefits

No dangerous `rm -rf` commands in state files. Each item type uses the appropriate removal command. Failures on individual items don't halt the rest of the process.

### Upgrade Behavior

When upgrading a package, the new `owned_items` list replaces the old one. Files the old version owned but the new version does not are automatically cleaned up during the upgrade, so they won't be orphaned on disk.

### Example installed.json Structure
```json
{
  "myapp": {
    "version": "2.0.0",
    "owned_items": [
      {"path": "/usr/bin/myapp", "type": "file"},
      {"path": "/etc/myapp/myapp.conf", "type": "file"},
      {"path": "/usr/share/man/man1/myapp.1.gz", "type": "file"},
      {"path": "myapp.service", "type": "service"},
      {"path": "myappuser", "type": "user"}
    ],
    "safety": "strict",
  }
}
```

### Removal Process

1. **Remove**: stops services, removes owned items, then runs any manual remove lines
2. **Purge**: removes owned items and manual lines, then runs config/data cleanup from `purge_begin`
3. Items are removed in reverse order (children before parents)
4. Individual failures don't stop the rest of the process

---

## Runtime Behavior

- **Build directory**: All commands run in `~/.cache/alps/more/<package>/`
- **Working dir**: Commands run in build directory, no manual `cd` needed
- **Mirror resolution**: Uses `servers=` field or defaults to GitHub Pages + Codeberg
- **Fakeroot**: 
  - **Strict mode**: Build commands run in fakeroot if available, file operations run after without fakeroot
  - **Free mode**: Never uses fakeroot
  - **Termux**: Skips fakeroot (owns its prefix)
  - **macOS**: Skips fakeroot (not available)
- **Deferred execution**: File installation macros run after all build commands complete
- **Immediate execution**: Archives, services, user management run during build phase
- **Cleanup**: On install/upgrade failure, removes tracked owned items automatically
- **macOS-specific behavior:**
  - No fakeroot wrapping (not available on macOS)
  - No systemd support (service macros are no-ops)
  - No user management (user macros are no-ops)
  - Respects Homebrew prefix for install paths
  - Uses macOS-standard directories for state and cache

---

## Validation & Safety

Checks before install:
1. `arch` matches your CPU
2. `os` matches your distro
3. `deps` binaries exist (`exec.LookPath`)
4. `cmd_begin`/`cmd_end` defined (required)
5. **Strict mode**: `remove_begin` optional; auto-generated from macros
6. **Free mode**: `remove_begin`/`remove_end` required

The same checks re-run on every `alps more upgrade`, so a package cannot be
upgraded to a revision that drops your architecture, distro or dependencies.

Safety features:
- Strict mode rejects dangerous patterns (`rm -rf /`, etc.)
- Fakeroot during build in strict mode, so full root is never needed
- Warns on sensitive system paths
- No `-y` flag for repo installs (explicit confirmation required)
- Full preview before execution
- Snapshot saved to `installed.json` even if the repo disappears later
- Owned items tracked for safe removal
- Downloads are HTTPS-only, SHA-256 verified, size-limited (10MB manifests, 10MB scripts, 100MB `{DOWNLOAD}` payloads by default, per-file `{SIZE}` caps)
- Atomic cache writes prevent partial corruption
- Host whitelist only, with no broad suffix matching
- Generated scripts shown before they run

### Macro Downloads (`{DOWNLOAD}` / `{BASH_RUN}`)

Macros only require **HTTPS**. Any host is allowed since the ALPSMORE maintainer controls which URLs are in their file.

---

## State Files

| File | Location | Purpose |
|-|-|-|
| `main.txt` | `/var/cache/alps/more/main.txt` | Cached repo index (Termux: `$PREFIX/var/cache/alps/more/`, macOS: `~/Library/Caches/alps/more/main.txt`) |
| `installed.json` | `/var/lib/alps/installed.json` | Installed packages + owned items (Termux: `$PREFIX/var/lib/alps/`, macOS: `~/Library/Application Support/alps/installed.json`) |

Cache expires after 90 days; run `alps more update` to refresh.

---

## Repo Layout (alps-more)

The official alps-more repo can use the entry-list layout:

- `main.txt` is only a list of entry filenames, one per line:
  ```
  foo.txt
  bar.txt
  ```
  Blank lines and `#` comments are ignored. Each line must end in `.txt`.
  The name before `.txt` must be a valid package name.
- Each `/entry/<name>.txt` file holds one normal ALPSMORE entry (`[name]`
  section, fields, `cmd_begin`/`cmd_end`, checksums, ...).

`alps more update` detects the layout:

- If `main.txt` has `[name]` sections, it is parsed as the old full manifest.
- If it is a filename list, alps fetches every `/entry/<name>.txt` relative
  to the final `main.txt` URL after redirects (in parallel, up to 8 at a time)
  and caches the combined manifest locally. All other commands read that cache
  as before.
- If the selected mirror cannot serve the full entry set, alps retries the
  other `main.txt` mirrors before failing the update.

Size caps: an entry list may name at most 1000 entries; each entry download
and the merged manifest are capped at 10 MB total (a shared byte budget
across all entry fetches), and the whole merge must finish within 60 seconds.

Errors (bad list line, duplicate name, missing entry file, entry file without
its matching `[name]` section first, or with more than one entry, or exceeding
the size/time caps) stop the update and leave the old cache intact.

---

## Publishing

**Option 1:** Submit PR to [adrianpriza-ai/alps-more](https://github.com/adrianpriza-ai/alps-more)

**Option 2:** Self-host on GitHub/GitLab
- Place `ALPSMORE` at repo root
- Users install: `alps more install github.com/you/repo@branch` (branch required)
- **Security**: Branch specification is required (no mutable HEAD/main/master fallbacks)

**Checklist:**
- [ ] `arch` + `os` fields defined
- [ ] `cmd_begin`/`cmd_end` blocks present (required)
- [ ] **Strict mode**: Remove lines optional (auto-generated from macros)
- [ ] **Free mode**: Remove lines required (no auto-generation)
- [ ] `purge_begin` for config/data cleanup (optional)
- [ ] Set appropriate `safety` mode

---

## Hardening Notes

The `more/` package has been reviewed and hardened. Key security improvements that affect ALPSMORE behavior:

- `{DOWNLOAD}` is capped at 100 MB by default. A bad mirror can't make alps slurp arbitrary amounts of data; packages that need more declare `{SIZE} unl` per file.
- `{BASH_RUN}` scripts are capped at 10 MB. Bash scripts should never be that large.
- Manifest downloads are capped at 10 MB.
- Manifests and scripts run from a private per-run scratch directory (`0700`, mode `0600` for the manifest). Two concurrent alps runs no longer clobber each other, and the old fixed `.alps_runner.txt` symlink-attack surface is gone.
- All download paths share one capped fetcher and one streaming/atomic writer, so the size limit and digest check can't regress.
- Macro-generated shell commands now quote `source`/`dest`/`service`/`dir` via `shellQuote`, and parent directories are computed in Go (`filepath.Dir`) instead of `$(dirname …)` in the shell. Paths with spaces no longer break installs, and `$(…)` in a macro argument is no longer executed.
- `installed.json` read-modify-write is serialized across goroutines and processes via a mutex plus an advisory flock on a `.lock` file.
- `alps more search` also matches `Author` and `Deps`, not just name/description.
- The progress bar hides its `\r`/`\033[K` control characters when stdout isn't a TTY.

## Best Practices

1. Define `arch` and `os` to prevent installs on unsupported systems
2. Use structured macros (`{INSTALL_BIN}`, etc.) for automatic cleanup
3. Set `safety = strict` unless you need full control
4. Make scripts idempotent so they're safe to re-run
5. Set `version` to enable upgrade detection
6. List dependencies in `deps` for pre-install validation

---

## Troubleshooting

| Issue | Solution |
|-|-|
| Package not found | Run `alps more update` |
| Cache missing/expired | Run `alps more update` |
| Wrong architecture | Check `arch` field supports your CPU |
| Missing deps | Install listed binaries first |
| Items not removed on uninstall | Check if using structured macros for tracking |
| Permission errors in strict mode | Install fakeroot package |
| Service not starting | Check `{ENABLE_SERVICE}` and `{START_SERVICE}` usage |
| Missing remove commands in free mode | Add `remove_begin`/`remove_end` blocks (required in free mode) |

### Requirements

**Common (all platforms):**
- bash/sh
- tar & unzip
- GNU coreutils

**Linux-specific:**
- fakeroot (for strict mode)
- systemctl (for service macros)
- useradd/userdel (for user management)

**macOS:**
- Most tools included with macOS
- Homebrew (optional, for additional tools)

**Termux:**
- Uses Termux environment
- No additional requirements

**Debug locations:**
- Installed:
  - Linux: `/var/lib/alps/installed.json`
  - Termux: `$PREFIX/var/lib/alps/installed.json`
  - macOS: `~/Library/Application Support/alps/installed.json`
- Cache:
  - Linux: `/var/cache/alps/more/main.txt`
  - Termux: `$PREFIX/var/cache/alps/more/main.txt`
  - macOS: `~/Library/Caches/alps/more/main.txt`
- Build: `~/.cache/alps/more/<package>/` (all platforms)
