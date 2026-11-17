# Security audit handoff — alps

Audit date: 2026-11-01. Source ref: `main` @ fbed05a (clean worktree).
Method: 6 parallel source hunters (runner/priv, AUR, alps-more, backends, CLI/UI/completion, CI),
findings validated against source by the parent. Every item below is a confirmed
trust-boundary issue with a concrete fix. Checked-off = fixed.

All items were fixed in the working tree (uncommitted) and verified:
`go build ./...`, `go vet ./...`, and the full test suite (14 packages) pass;
both workflow files parse as valid YAML; the hardened bash-completion helper
was functionally verified to treat cached wordlists as data (no command
substitution), and hostile manifest section names are rejected at parse time.

## HIGH

- [x] **H1. `ext::` / flag-shaped VCS source URLs reach `git ls-remote`, `hg identify`, `svn info` — code exec with no PKGBUILD review.**
  `aur/vcs.go` `splitVCSEntry` only strips the `git+`/`hg+`/`svn+` prefix; `s.URL` goes
  straight to `gitRevision()`/`hgRevision()`/`svnRevision()`. Git's `ext::` transport runs
  the rest of the URL via `/bin/sh -c`; a leading `-` reaches the VCS tool as an option.
  Trigger: `alps aur upgrade` scans every installed `-git` package's PKGBUILD `source=()`
  — no review gate on that path.
  Fix: scheme allowlist (https/http/ssh/git + non-dash local path) in `splitVCSEntry`;
  reject `ext::`, `fd::`, and any leading `-`.

- [x] **H2. HTTP redirects bypass the forge allowlist, HTTPS-only rule, and all URL validation.**
  `more/fetch.go` `fetchBytes`, `more/download.go` `httpClient`, and the `resolveServer`
  probe have no `CheckRedirect`; Go follows up to 10 hops to any http/https target,
  including https→http downgrade. `validate()` runs on the initial URL only.
  Fix: `CheckRedirect` on every client that re-runs the caller's validate per hop and
  requires https.

- [x] **H3. Bash completion executes command substitution from cached package names.**
  `completion/completion.go` genBash emits `COMPREPLY=($(compgen -W "$(...)" -- "$cur"))`;
  `compgen -W` word-expands entries including `$(...)`/backticks. Name sources are
  unvalidated: `more/validate.go` parses `[name]` with no charset check,
  `more/state.go MarkInstalledRecord` uses manifest section names as keys, and
  `main.go appendAURNamesCache` re-trusts every pre-existing cache line. One crafted
  index line fires on the next Tab press in any bash session with the completion loaded.
  Fix: validate names with `platform.ValidatePkgName` at the three write boundaries and
  harden genBash to a read-loop that never re-expands.

- [x] **H4. `alps aur build-local` builds and root-installs AUR dep PKGBUILDs before any review.**
  `aur/install.go` BuildLocal: `buildAndInstall(aurPkg, ...)` loop runs each dependency's
  arbitrary PKGBUILD shell code and `pacman -U`-installs it as root *before*
  `reviewAndConfirmLocalBuild` shows the user anything; dep PKGBUILDs are never reviewed.
  Fix: review the local PKGBUILD and each resolved AUR dep before building any of them.

## MEDIUM

- [x] **M1. Remove/purge manifest lines run via `sudo sh -c` with strict-mode protections disabled.**
  `more/parser.go processLines`: `if isRemovalOp(op) { currentSection = "afterEnv" }` and
  `shouldStripEscalation` only covers install/upgrade — every remove/purge line is
  escalated verbatim; lines persist in installed.json and replay at later remove time.
  Fix: in strict mode strip escalation from remove/purge lines too and reject
  sudo/doas/pkexec-prefixed remove lines instead of executing them.

- [x] **M2. `installWithHelper` runs paru/yay as the current uid — under `sudo alps` that is root.**
  `aur/install.go installWithHelper` uses `exec.Command(helper, ...)` with no euid check;
  the built-in makepkg path carefully refuses root, the helper path doesn't.
  Fix: refuse to delegate to a helper when euid == 0 (helpers run makepkg unprivileged).

- [x] **M3. PKGBUILD review defaults are consent-traps.**
  "Review PKGBUILDs before building?" defaults to No (`aur/install.go:271`) and declining
  the diff view counts as a completed review (`:355`, `return true, nil`).
  Fix: default the review prompt to Yes; on diff-decline fall through to the full-file
  view instead of treating it as reviewed.

- [x] **M4. `{SERVER}` mirror: no https check for probes and raw interpolation into shell lines.**
  `more/fetch.go resolveServer` HEAD-probes any scheme from the manifest `servers =` list;
  `more/macros.go replaceVars` substitutes `{SERVER}` unquoted (every other macro value
  goes through `shellQuote`).
  Fix: require https for mirror entries; quote `{SERVER}` at substitution.

- [x] **M5. Dash-prefixed args become "package names" forwarded to sudo-elevated managers with no `--`.**
  `internal/pkgregistry.ParseFlagsExt` default-branch appends unknown `-args` to `pkgs`;
  `extra/extra.go buildVerbArgs` appends them verbatim into `priv.Command("snap", ...)`
  and the native-manager paths. AUR already guards (`aur/install.go` rejects leading `-`).
  Fix: reject flag-shaped operands in ParseFlagsExt (matches the AUR guard) and pass `--`
  before operands where the backend supports it.

- [x] **M6. Remote strings (AUR descriptions/URLs/names, manifest fields) printed without control-char sanitization.**
  `aur/aur.go` PrintSearchResult/PrintPackageInfo and `ui/ui.go` PrintRepoEntry/
  PrintRepoSearchResult `fmt.Fprintf` remote text straight to the terminal; OSC/C0
  sequences can rewrite screen/title/clipboard.
  Fix: strip C0 controls except `\n` and neutralize ESC before printing remote strings.

- [x] **M7. AUR RPC dependency strings reach pacman/vercmp argv unvalidated; `ValidatePkgName` allows leading `-`.**
  `aur/pacman.go` (`pacman -T`, `-Si`, `vercmp`) and `aur/install.go installRepoDeps`
  append raw dep strings; `platform.ValidatePkgName` accepts `-foo`. Currently blocked
  only by accident.
  Fix: reject leading `-` in ValidatePkgName; validate dep names after
  `stripVerConstraint`; add `--` before target lists.

## LOW

- [x] **L1. `{BASH_RUN}` verify-then-execute gap: plain `os.WriteFile` follows a pre-planted symlink.**
  `more/macros.go executeBashRun` verifies the in-memory digest then `os.WriteFile`s to a
  never-cleaned build dir and executes the path in a separate process; `download.go`
  `.tmp` sibling is also symlink-following. Fix: temp file + rename discipline (mirrors
  the existing DOWNLOAD path) and reject symlinks in the build dir.

- [x] **L2. `IsTermux()` trusts spoofable env and disables all privilege checks.**
  `platform/platform.go IsTermux` returns true on `TERMUX_VERSION`/`PREFIX` alone;
  `priv.DecidePrivilege` short-circuits to no-escalation.
  Fix: require the Termux prefix directory to actually exist.

- [x] **L3. `SUDO_USER` trusted for cache-path selection without an euid gate.**
  `platform.UserCacheRoot` honors `SUDO_USER` even when euid != 0; AUR builds then
  happen under an attacker-chosen home. Fix: only honor `SUDO_USER`/`DOAS_USER` when
  running as root.

- [x] **L4. `edit-sources` runs `$EDITOR` as root without the `editorIsSafe` hardening used elsewhere.**
  `main.go runEditSources` vs `aur/aur.go editorIsSafe`. Fix: reuse `editorIsSafe`
  (reject metacharacters/flags/multi-word) with a safe default.

- [x] **L5. Replayed service names / owned paths from installed.json reach root `systemctl`/`rm` unvalidated.**
  `more/cleanup.go` uses recorded `InstalledItem.Path` values with only `filepath.Base()`.
  Fix: validate recorded service names (charset) when stored and use `--` where supported.

- [x] **L6. installed.json writers use different lock files for root vs user.**
  `more/state.go acquireInstalledLock` picks a lock path based on euid → concurrent
  root/user runs race on the same state file. Fix: single well-known lock path.

- [x] **L7. AUR repo sync verifies the stored remote URL but `insteadOf` rewriting still applies at fetch time.**
  `aur/install.go verifyAURRemote` comment promises protection `~/.gitconfig` rewriting
  defeats. Fix: run AUR fetch/pull with `GIT_CONFIG_GLOBAL=/dev/null` (AUR is public;
  no credentials needed).

## CI / supply chain (.github/workflows, release process)

- [x] **C1. All third-party Actions pinned to mutable tags.** Pin every `uses:` to a
  full commit SHA (fetched via `git ls-remote` at fix time).
- [x] **C2. Workflow input interpolated into `run:` blocks.** `release.yml` splices
  `${{ inputs.tag || github.ref_name }}` into shell; route through `env:` instead.
- [x] **C3. GPG passphrase on process argv.** Use `--passphrase-fd` with an env-sourced
  fd instead of `--passphrase "${{ secrets... }}"`.
- [x] **C4. `contents: write` granted to every job.** Top-level `contents: read`;
  per-job write only where needed.
- [x] **C5. REPO_TOKEN embedded in the clone URL.** Use a `http.extraheader`
  authorization instead of `https://x-access-token:...@github.com/...`.
- [x] **C6. Signing key exported without a fingerprint and "verified" against itself.**
  Export with explicit fingerprint; assert the published keyring is byte-identical to
  `packaging/alps-archive-keyring.gpg`.
- [x] **C7. Android NDK downloaded without checksum.** Pin and verify SHA-256 against
  Google's published value.
- [x] **C8. SHA256SUMS generated but unsigned.** Clearsign with the release GPG key in
  the same job.
- [x] **C9. `govulncheck@latest` in CI.** Pin a specific version.
- [x] **C10. `curl | sh` install + blind TOFU keyring install documented.** README/
  release notes: add fingerprint verification step and a two-step (download, check,
  run) install variant.

## Not carried forward (assessed, no fix needed)

- Backend stubs (apt/dnf/pacman/zypper/apk/brew) — no exec sinks.
- `dispatch` package — dead code, no reachable sink.
- Empty `go.sum` — repo has zero third-party deps; correct as-is.
- Makefile — no curl|sh, no unsafe writes.
- `su -c` fallback and `shellQuote`/`shellEscape` — correctly implemented.
- Build-dir path traversal — blocked by `ValidatePkgName` (after M7 hardening).
