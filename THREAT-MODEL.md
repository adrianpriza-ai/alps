# Threat model: alps
<!-- threat-model-format: 1 -->

## System
alps is a Go command-line package manager front end for Linux, macOS, and Android/Termux. It runs on the user's machine and often runs parts of its work through `sudo` or `doas` as root. It reads package indexes and package metadata from the `alps-more` repository, the AUR, package registries, and local files. It installs packages with the system package manager and builds AUR packages with `makepkg`. It has zero third-party Go dependencies. Tests (`*_test.go`), documentation (`README.md`, `packaging/`), and CI files do not ship in the binary.

## Principals
- P1 Network attacker: controls the network path between the user and remote hosts. Controls: HTTP responses, redirects, DNS answers, and timing on cleartext links.
- P2 Remote data author: controls data the tool downloads from third parties: the alps-more index, AUR RPC responses and AUR git repositories, GitHub release metadata, and mirror URLs. Not trusted: this data is untrusted input.
- P3 Package author: writes PKGBUILDs, APKBUILDs, and package archives that the user builds or installs. Trusted for: choosing what code runs after the user reviews it. Not trusted for: shell escaping, path safety, or safe argv.
- P4 Same-user local process: another process running as the user, and files the user owns but did not create (cache, state, `~/.gitconfig`). Not trusted for: cache contents, environment variables such as `EDITOR`, `PAGER`, `BROWSER`, and `SUDO_USER`/`DOAS_USER`/`TERMUX_VERSION`.
- P5 Local user (operator): the person who runs `alps` and answers the prompts. Trusted for: choosing package names, flags, config aliases, and approving PKGBUILD review prompts. Not trusted for: safe handling of attacker-controlled strings that reach the terminal.
- P6 Project-controlled HTTPS hosts: GitHub (`github.com`, `api.github.com`) and the alps-more repository host. Trusted (assumed) for: authenticity of release metadata, `SHA256SUMS`, `PKGBUILD`/`APKBUILD` build files, and the alps-more index, through TLS.
- P7 Root: the uid `alps` escalates to for package installs. It runs commands chosen by the code, not by remote data.

## Assets
- A1 Root execution: code run as root through a weakened argument, a trojan package, or an unvetted build.
- A2 User account integrity: files in the user's home, cache, and shell startup written or changed by an attacker.
- A3 Installed package integrity: a wrong or substituted package archive or AUR checkout installed as trusted.
- A4 Terminal and shell state: screen, title, clipboard, and command line of the user's shell.
- A5 Release artifact integrity: the signed release binary, checksums, and keyring that users install.

## Wanted
- W1 A remote or package string reaches an argv of a privileged tool (`pacman`, `apt`, `sudo`, `systemctl`, `rm`, git) without validation or `--` separation. Where: S1, S2, S3, S4.
- W2 A downloaded or built package, archive, PKGBUILD, or build file is installed or run before its integrity or source is tied to what the user reviewed. Where: S1, S3, S5.
- W3 A symlink, path traversal, or private-path escape lets an attacker write or read outside the intended cache, temp, or build directory. Where: S1, S2, S3, S5.
- W4 Untrusted text reaches a terminal, shell completion, or editor path and runs code or forges terminal output. Where: S2, S3, S4, S6.
- W5 A non-HTTPS URL, unchecked redirect, or wrong host lets a network attacker replace a package, index, or release artifact. Where: S1, S2, S3, S5.
- W6 A release workflow runs untrusted input or ships unsigned or self-verified artifacts. Where: S7.

## Not wanted
- N1 Missing Claude/Codex-style backend stubs (`backend/apt`, `backend/dnf`, and similar). Reason: they have no exec sinks. Source: audit 1, "Not carried forward".
- N2 An empty `go.sum`. Reason: the repository has zero third-party Go dependencies. Source: audit 1, "Not carried forward".
- N3 The `Makefile` build helpers. Reason: no `curl | sh` and no unsafe writes. Source: audit 1, "Not carried forward".
- N4 The local user's own choices in `alps` config, aliases, and prompts. Reason: the operator is a trusted party. Source: audit 3.

## Validation
- V1 A finding names the attacker (P1-P5), the input they control, the entry point, and the sink that runs with privilege or crosses a boundary.
- V2 A finding shows the exact check that is missing or bypassed, with file and symbol, and why the existing control does not stop the path.
- V3 For argument or shell findings, show a concrete hostile input and the resulting argv or command line. "Could be misused" is not enough.
- V4 For integrity findings, show that the unchecked file differs from the reviewed source (commit, hash, or signature).
- V5 Checks named by the audits: `go build ./...`, `go vet ./...`, `go test .`, `go test ./aur/...`, and `gofmt -l .`. Focused tests exist in `install_file_test.go`, `more/*_test.go`, `aur/*_test.go`, and `selfupdate/selfupdate_test.go`.

## Surfaces
### S1 Local and URL package installs
- paths: `install_file.go`
- reached by: P1, P3, P4, P5
- input: package URLs, local package file paths, and download responses.
- invariants:
  - I1 Only `https://` package URLs are accepted; plain HTTP is rejected. Enforced: `install_file.go` `packageNameFromURL`, `installFromURL`, `downloadPackageFile`.
  - I2 Redirects must stay on HTTPS. Enforced: `install_file.go` `newSecureDownloadClient`.
  - I3 URL file names reject path separators, `.`, `..`, NUL, and non-HTTP schemes; downloads stay in a private temp directory and are capped in size. Enforced: `install_file.go` `packageNameFromURL`, `downloadPackageFile`.
  - I4 Local installer operands are absolute or after `--`. Enforced: `install_file.go` `installLocalPackage`, `runLocalCommand`.
- sinks: system package manager as root, `apk --allow-untrusted`, Android package manager, macOS `installer`/`hdiutil`.

### S2 alps-more index, parser, and macros
- paths: `more/**`
- reached by: P1, P2, P4
- input: the alps-more index file, cached state (`installed.json`), mirror list, and cached names.
- invariants:
  - I1 Remote and local strings printed to the terminal are sanitized. Enforced: `ui` `SanitizeRemote` and print sites in `more/`.
  - I2 Package names are validated before use as keys, cache lines, or arguments. Enforced: `platform` `ValidatePkgName`, `more/validate.go` `Parse`, `more/state.go` `MarkInstalledRecord`.
  - I3 Mirror URLs must be HTTPS, and `{SERVER}` and other macros are shell-quoted. Enforced: `more/fetch.go` `resolveServer`, `more/macros.go` `replaceVars`.
  - I4 Every HTTP client re-checks HTTPS on each redirect. Enforced: `more/fetch.go` `newRedirectSafeClient`, `fetchBytes`.
  - I5 Remove/purge escalation is stripped in strict mode; write and extract paths stay inside the build directory and reject symlinks. Enforced: `more/parser.go`, `more/macros.go` `validateSafePath`, `more/download.go`.
- sinks: elevated shell lines, `pacman`/package manager, `curl`/download, file writes, terminal output.

### S3 AUR install, build, and VCS probe
- paths: `aur/**`
- reached by: P1, P2, P3, P4
- input: AUR RPC metadata, PKGBUILDs, VCS source URLs, package archives, cache contents, and user review choices.
- invariants:
  - I1 Users review the full local PKGBUILD and each AUR dependency PKGBUILD before any build or install; prompts default to showing content. Enforced: `aur/install.go` `reviewPKGBUILD`, `BuildLocal`.
  - I2 A cache archive is reused only when tied to the reviewed commit and PKGBUILD hash; a missing `.sig` blocks reuse unless the user confirms. Enforced: `aur/install.go` `buildAndInstall`, `findReusableBuiltPackage`.
  - I3 GPG verification runs unprivileged with a sanitized env and requires a trusted status from the pinned keyring; signature checking is not bypassed. Enforced: `aur/install.go` `verifyPGPSignature`.
  - I4 Helpers never run as root; AUR git calls drop privilege and ignore global and system git config; the AUR checkout path rejects symlinks. Enforced: `aur/install.go` `installWithHelper`, `syncAURRepo`, `aur/pacman.go` `unprivilegedCommand`, `aurGitEnv`.
  - I5 VCS sources allow only `https://` and `ssh://` network URLs, reject `ext::`/leading `-`/`file://`, and package and dependency names reject leading `-`. Enforced: `aur/vcs.go` `splitVCSEntry`, `validateVCSURL`, `platform` `ValidatePkgName`.
  - I6 Remote strings printed by AUR code are sanitized. Enforced: `ui` `SanitizeRemote` at `aur/` print sites.
- sinks: `makepkg` and PKGBUILD shell as the invoking user, `pacman -U` as root, `git`/`hg`/`svn`, `gpg`, terminal output.

### S4 Extra backends and package-manager argument parsing
- paths: `extra/**`, `internal/pkgregistry/**`, `backend/**`
- reached by: P4, P5
- input: command-line package names and flags for apt, dnf, zypper, yum, pacman, apk, brew, snap, flatpak, and Scoop.
- invariants:
  - I1 Flag-shaped operands are rejected and never forwarded to sudo-elevated managers; `--` separates operands where supported. Enforced: `extra/extra.go` `ParseFlagsExt`, `internal/pkgregistry/pkgregistry.go` `ParseFlagsExt`.
  - I2 Arguments are passed as argv arrays with no shell expansion. Enforced: `extra/extra.go` command builders.
  - I3 Package-manager self-update uses fixed command templates and validated package owner names. Enforced: `selfupdate/selfupdate.go` `validPkgName`, `managerInstall`.
- sinks: sudo package managers, Snap, Homebrew, Flatpak, Scoop.

### S5 Self-update and release asset install
- paths: `selfupdate/**`, `main.go`
- reached by: P1, P2, P4, P6
- input: GitHub release API JSON, `SHA256SUMS`, downloaded binary and completions, build files (`PKGBUILD`, `APKBUILD`), and the running executable path.
- invariants:
  - I1 API, checksum, binary, and build-file downloads require HTTPS and refuse non-HTTPS redirects; sizes are capped. Enforced: `selfupdate/selfupdate.go`, `main.go` `runSelfUpdate`.
  - I2 The SHA-256 of the downloaded binary is verified before replacement; replacement uses temp file + rename. Enforced: `selfupdate/selfupdate.go` `ParseChecksum`, `main.go` `runUpdateSteps`.
  - I3 Package-owner lookups (`dpkg -S`, `pacman -Qo`, `rpm -qf`, `apk info --who-owns`) are validated before use in sudo steps. Enforced: `selfupdate/selfupdate.go` `dpkgOwner`, `pacmanOwner`, `rpmOwner`, `apkOwner`, `validPkgName`.
  - I4 `buildLocalAPKBUILD` refuses to run `abuild` as root and drops to the invoking user after name validation; `IsTermux` requires the Termux prefix to exist. Enforced: `main.go` `buildLocalAPKBUILD`, `platform/platform.go` `IsTermux`.
- sinks: replacing the `alps` binary, writing completions, sudo package-manager installs, `abuild`.

### S6 Shell completion generation
- paths: `completion/**`
- reached by: P2, P4, P5
- input: cached package names from the index, AUR, and repo lists, plus shell type.
- invariants:
  - I1 Generated bash completion treats package names as data and never re-expands them through `compgen -W`. Enforced: `completion/completion.go` `genBash`.
  - I2 Cached names are validated when written. Enforced: `more/state.go`, `more/validate.go`, `main.go` `appendAURNamesCache`.
- sinks: shell command line of the user's interactive shell.

### S7 CI and release pipeline
- paths: `.github/workflows/*.yml`
- reached by: P1, P2, P4
- input: workflow inputs, repository tags, secrets, and downloaded tools and Actions.
- invariants:
  - I1 Every third-party Action is pinned to a full commit SHA; `govulncheck` and Android NDK are pinned and NDK is checksum-verified. Enforced: `.github/workflows/*.yml`.
  - I2 Workflow inputs reach shell only through `env:`, never direct `run:` interpolation. Enforced: `.github/workflows/release.yml`.
  - I3 Least privilege: top-level `contents: read`, write only on jobs that need it; tokens go through `http.extraheader`, not clone URLs. Enforced: `.github/workflows/*.yml`.
  - I4 GPG passphrase is passed through a file descriptor, the exported key matches the published keyring by fingerprint and bytes, and `SHA256SUMS` is clearsigned. Enforced: `.github/workflows/release.yml`.
- sinks: publishing release binaries, checksums, keyring, and updates.

## Global invariants
- G1 Privileged commands receive validated operands and never run attacker-controlled shell text. Enforced: `priv/`, `platform` `ValidatePkgName`, `internal/pkgregistry/pkgregistry.go` `ParseFlagsExt`, `aur/install.go`.
- G2 Remote and local untrusted strings are sanitized before terminal output. Enforced: `ui/ui.go` `SanitizeRemote` and all print sites.
- G3 Network fetches require HTTPS and re-check on every redirect. Enforced: `install_file.go` `newSecureDownloadClient`, `more/fetch.go` `newRedirectSafeClient`, `aur/aur.go`, `selfupdate/selfupdate.go`.
- G4 The repository has no third-party Go dependencies. Enforced: `go.mod` `go.sum`.
