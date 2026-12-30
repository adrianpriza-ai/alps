#!/bin/sh
# Usage: curl -fsSL https://alps-project.pages.dev/install.sh | sh
#    or: wget -qO- https://alps-project.pages.dev/install.sh | sh

set -e

REPO="adrianpriza-ai/alps"
SITE_URL="https://alps-project.pages.dev"
BASE_URL="https://github.com/$REPO/releases/latest/download"
API_URL="https://api.github.com/repos/$REPO/releases/latest"

UNAME=$(uname -s)
MACOS=0
LINUX=0
case "$UNAME" in
    Darwin) MACOS=1 ;;
    Linux) LINUX=1 ;;
esac

is_utf8() {
    case "${LC_ALL:-${LC_CTYPE:-${LANG:-}}}" in
        *UTF-8*|*utf-8*|*UTF8*|*utf8*) return 0 ;;
    esac
    return 1
}

if [ -t 1 ] && is_utf8; then
    GREEN='\033[0;32m'; BLUE='\033[0;34m'; YELLOW='\033[0;33m'
    RED='\033[0;31m'; BOLD='\033[1m'; DIM='\033[2m'; RST='\033[0m'
    SYM_INFO='◆'; SYM_OK='✓'; SYM_WARN='⚠'; SYM_ERR='✗'
else
    if [ -t 1 ]; then
        GREEN='\033[0;32m'; BLUE='\033[0;34m'; YELLOW='\033[0;33m'
        RED='\033[0;31m'; BOLD='\033[1m'; DIM='\033[2m'; RST='\033[0m'
    else
        GREEN=''; BLUE=''; YELLOW=''; RED=''; BOLD=''; DIM=''; RST=''
    fi
    SYM_INFO='[INFO]'; SYM_OK='[ OK ]'; SYM_WARN='[WARN]'; SYM_ERR='[ERRO]'
fi

info()  { printf "  ${BLUE}${SYM_INFO}${RST}  %s\n" "$1"; }
ok()    { printf "  ${GREEN}${SYM_OK}${RST}  %s\n" "$1"; }
warn()  { printf "  ${YELLOW}${SYM_WARN}${RST}  %s\n" "$1"; }
die()   { printf "  ${RED}${SYM_ERR}${RST}  %s\n" "$1" >&2; exit 1; }

is_https_url() {
    case "$1" in
        https://*) return 0 ;;
    esac
    return 1
}

http_get() {
    _http_get_url="$1"
    is_https_url "$_http_get_url" || die "Refusing non-HTTPS URL: $_http_get_url"
    if command -v curl >/dev/null 2>&1; then
        curl -fsSL --proto '=https' --proto-redir '=https' "$_http_get_url" && return 0
    fi
    if command -v wget >/dev/null 2>&1; then
        wget -qO- --timeout=30 --tries=3 "$_http_get_url" && return 0
    fi
    if command -v curl >/dev/null 2>&1 || command -v wget >/dev/null 2>&1; then
        die "Download failed: $_http_get_url"
    fi
    die "Neither curl nor wget is installed."
}

download_file() {
    _download_url="$1"
    _download_dest="$2"
    is_https_url "$_download_url" || die "Refusing non-HTTPS URL: $_download_url"
    if command -v curl >/dev/null 2>&1; then
        if curl -fsSL --proto '=https' --proto-redir '=https' "$_download_url" -o "$_download_dest"; then
            return 0
        fi
        rm -f "$_download_dest"
    fi
    if command -v wget >/dev/null 2>&1; then
        if wget -qO "$_download_dest" --timeout=30 --tries=3 "$_download_url"; then
            return 0
        fi
        rm -f "$_download_dest"
        die "Download failed: $_download_url"
    fi
    die "Neither curl nor wget is installed."
}

validate_version() {
    case "$1" in
        v[0-9]*) return 0 ;;
    esac
    return 1
}

verify_checksum() {
    file_path="$1"
    file_name="$2"
    sha_tmp=""
    sha_tmp="$(mktemp "${TMPDIR:-/tmp}/alps_sha_XXXXXX")"
    
    info "Verifying checksum..."
    if ! download_file "$BASE_URL/SHA256SUMS" "$sha_tmp" 2>/dev/null; then
        rm -f "$sha_tmp"
        die "Could not download SHA256SUMS for verification."
    fi
    
    expected_sha=$(awk -v name="$file_name" '{
        f = $2
        sub(/^\*/, "", f)
        sub(/^\.\//, "", f)
        if (f == name) { print $1; exit }
    }' "$sha_tmp")
    rm -f "$sha_tmp"
    
    if [ -z "$expected_sha" ]; then
        die "Checksum for $file_name not found in SHA256SUMS."
    fi
    case "$expected_sha" in
        *[!0-9a-fA-F]*) die "Checksum entry for $file_name is not valid hex." ;;
    esac
    if [ "${#expected_sha}" -ne 64 ]; then
        die "Checksum entry for $file_name has the wrong length."
    fi
    
    if command -v sha256sum >/dev/null 2>&1; then
        actual_sha=$(sha256sum "$file_path" | cut -d' ' -f1)
    elif command -v shasum >/dev/null 2>&1; then
        actual_sha=$(shasum -a 256 "$file_path" | cut -d' ' -f1)
    else
        die "Neither sha256sum nor shasum is installed; cannot verify checksum."
    fi
    
    if [ "$actual_sha" != "$expected_sha" ]; then
        die "Checksum verification failed! The downloaded file may be corrupted or tampered with."
    fi
    ok "Checksum verified successfully."
}

is_termux() {
    [ -n "$TERMUX_VERSION" ] || [ "$PREFIX" = "/data/data/com.termux/files/usr" ]
}

is_macos() {
    [ "$MACOS" -eq 1 ]
}

detect_privileges() {
    if [ "$(id -u)" -eq 0 ]; then
        INSTALL_MODE="system"
        SUDO=""
        info "Running as root. Will install system-wide."
    else
        SUDO=""
        if command -v sudo >/dev/null 2>&1 && sudo -n true 2>/dev/null; then
            SUDO="sudo"
        elif command -v doas >/dev/null 2>&1 && doas -n true 2>/dev/null; then
            SUDO="doas"
        elif command -v sudo >/dev/null 2>&1 && [ -t 1 ]; then
            SUDO="sudo"
        elif command -v doas >/dev/null 2>&1 && [ -t 1 ]; then
            SUDO="doas"
        fi

        if [ -n "$SUDO" ]; then
            INSTALL_MODE="system"
            BIN_DIR="/usr/local/bin"
            info "$SUDO privileges detected. Will install system-wide."
        else
            INSTALL_MODE="user"
            BIN_DIR="$HOME/.local/bin"
            if command -v sudo >/dev/null 2>&1 || command -v doas >/dev/null 2>&1; then
                info "sudo/doas found but not usable (non-interactive or no passwordless access). Will install to user directory ($BIN_DIR)."
            else
                info "No sudo/root access available. Will install to user directory ($BIN_DIR)."
            fi
        fi
    fi
}

os_release_field() {
    [ -f /etc/os-release ] || return 1
    sed -n "s/^$1=//p" /etc/os-release | head -1 | tr -d '"'
}

is_debian_based() {
    case "$(os_release_field ID) $(os_release_field ID_LIKE)" in
        *debian*|*ubuntu*) return 0 ;;
    esac
    return 1
}

is_arch_based() {
    case "$(os_release_field ID) $(os_release_field ID_LIKE)" in
        *arch*) return 0 ;;
    esac
    if command -v pacman >/dev/null 2>&1 && command -v makepkg >/dev/null 2>&1; then
        return 0
    fi
    return 1
}

is_alpine() {
    case "$(os_release_field ID) $(os_release_field ID_LIKE)" in
        *alpine*) return 0 ;;
    esac
    if command -v apk >/dev/null 2>&1 && command -v abuild >/dev/null 2>&1; then
        return 0
    fi
    return 1
}

detect_arch() {
    case "$(uname -m)" in
        x86_64)        echo "amd64" ;;
        aarch64|arm64) echo "arm64" ;;
        armv7l|armv7*) echo "armv7" ;;
        *) die "Unsupported architecture: $(uname -m)" ;;
    esac
}

get_latest_version() {
    ver=""
    ver=$(http_get "$API_URL" 2>/dev/null | grep '"tag_name"' | head -1 | sed 's/.*"tag_name": *"\([^"]*\)".*/\1/' || true)
    if ! validate_version "$ver"; then
        ver=$(http_get "https://github.com/$REPO/releases/latest" 2>/dev/null | grep -o 'releases/tag/[^"]*' | head -1 | sed 's|.*/||' || true)
    fi
    if validate_version "$ver"; then
        echo "$ver"
    fi
}

get_installed_version() {
    command -v alps >/dev/null 2>&1 || return 0
    alps version 2>/dev/null | tr -d '\000-\037' | grep -o 'v[0-9][0-9A-Za-z.+-]*' | head -1 || true
}

setup_path() {
    bin_dir="$1"
    bin_dir="${bin_dir%/}"
    
    case ":$PATH:" in
        *:"$bin_dir":*) return 0 ;;
    esac
    
    warn "$bin_dir is not in your PATH."
    
    shell_profile=""
    shell_name=$(basename "${SHELL:-bash}")
    
    case "$shell_name" in
        bash)
            if [ -f "$HOME/.bashrc" ]; then
                shell_profile="$HOME/.bashrc"
            elif [ -f "$HOME/.bash_profile" ]; then
                shell_profile="$HOME/.bash_profile"
            fi
            ;;
        zsh)
            if [ -f "$HOME/.zshrc" ]; then
                shell_profile="$HOME/.zshrc"
            fi
            ;;
        fish)
            if [ -d "$HOME/.config/fish" ]; then
                shell_profile="$HOME/.config/fish/config.fish"
            fi
            ;;
    esac
    
    if [ -z "$shell_profile" ]; then
        if [ -f "$HOME/.profile" ]; then
            shell_profile="$HOME/.profile"
        fi
    fi
    
    if [ -n "$shell_profile" ]; then
        if grep -F "export PATH=\"\$PATH:$bin_dir\"" "$shell_profile" >/dev/null 2>&1; then
            ok "$bin_dir is already configured in $shell_profile"
            return 0
        fi
        info "Adding $bin_dir to PATH in $shell_profile..."
        if [ "$shell_name" = "fish" ]; then
            printf "\n# Added by ALPS installer\nfish_add_path %s\n" "$bin_dir" >> "$shell_profile"
        else
            printf "\n# Added by ALPS installer\nexport PATH=\"\$PATH:%s\"\n" "$bin_dir" >> "$shell_profile"
        fi
        ok "PATH updated. Please restart your terminal or run: source $shell_profile"
    else
        warn "Please add the following line to your shell configuration file:"
        printf "    export PATH=\"\$PATH:%s\"\n" "$bin_dir"
    fi
}

setup_completions() {
    alps_bin="$1"
    info "Setting up shell completions..."

    comp_tmp=$(mktemp -d "${TMPDIR:-/tmp}/alps_comp_XXXXXX") || return 0
    for comp_shell in bash fish zsh; do
        if "$alps_bin" completion "$comp_shell" > "$comp_tmp/alps.$comp_shell" 2>/dev/null; then
            continue
        fi
        warn "Could not generate $comp_shell completions."
        rm -f "$comp_tmp/alps.$comp_shell"
    done

    if [ "$INSTALL_MODE" = "system" ] && [ "$MACOS" -eq 0 ] && ! is_termux; then
        comp_bash_dir="/usr/share/bash-completion/completions"
        comp_fish_dir="/usr/share/fish/vendor_completions.d"
        comp_zsh_dir="/usr/share/zsh/site-functions"
        comp_bash_sudo="$SUDO"; comp_fish_sudo="$SUDO"; comp_zsh_sudo="$SUDO"
    elif is_termux; then
        comp_bash_dir="$PREFIX/share/bash-completion/completions"
        comp_fish_dir="$PREFIX/share/fish/vendor_completions.d"
        comp_zsh_dir="$PREFIX/share/zsh/site-functions"
        comp_bash_sudo=""; comp_fish_sudo=""; comp_zsh_sudo=""
    elif [ "$MACOS" -eq 1 ]; then
        comp_bash_dir="$HOME/.bash_completion.d"
        comp_fish_dir="$HOME/.config/fish/completions"
        comp_zsh_dir="/usr/local/share/zsh/site-functions"
        comp_bash_sudo=""; comp_fish_sudo=""; comp_zsh_sudo="$SUDO"
    else
        comp_bash_dir="$HOME/.local/share/bash-completion/completions"
        comp_fish_dir="$HOME/.config/fish/completions"
        comp_zsh_dir="$HOME/.zsh/completion"
        comp_bash_sudo=""; comp_fish_sudo=""; comp_zsh_sudo=""
    fi

    install_comp() {
        _shell="$1"; _dir="$2"; _use_sudo="$3"
        [ -f "$comp_tmp/alps.$_shell" ] || return 0
        if ! $_use_sudo mkdir -p "$_dir" 2>/dev/null; then
            warn "Could not create $_dir"
            return 0
        fi
        case "$_shell" in
            bash)
                sed 's/^complete -F _alps_completions alps$/complete -F _alps_completions alps alps-pm/' \
                    "$comp_tmp/alps.bash" | $_use_sudo tee "$_dir/alps" >/dev/null
                $_use_sudo ln -sf alps "$_dir/alps-pm" 2>/dev/null || true
                ;;
            fish)
                $_use_sudo tee "$_dir/alps.fish" < "$comp_tmp/alps.fish" >/dev/null
                sed 's/-c alps /-c alps-pm /g' "$comp_tmp/alps.fish" | \
                    $_use_sudo tee "$_dir/alps-pm.fish" >/dev/null
                ;;
            zsh)
                sed '1s/^#compdef alps$/#compdef alps alps-pm/' "$comp_tmp/alps.zsh" | \
                    $_use_sudo tee "$_dir/_alps" >/dev/null
                ;;
        esac
        ok "$_shell completion installed in $_dir"
    }

    if command -v bash >/dev/null 2>&1; then
        install_comp bash "$comp_bash_dir" "$comp_bash_sudo"
    fi
    if command -v fish >/dev/null 2>&1; then
        install_comp fish "$comp_fish_dir" "$comp_fish_sudo"
    fi
    if command -v zsh >/dev/null 2>&1; then
        install_comp zsh "$comp_zsh_dir" "$comp_zsh_sudo"
    fi

    rm -rf "$comp_tmp"
}

install_termux() {
    arch=""
    termux_arch=""
    bin_url=""
    dest=""
    tmp=""
    dest_pm=""

    if [ -z "$PREFIX" ]; then
        die "Termux detected but \$PREFIX is not set."
    fi

    arch=$(detect_arch)
    
    case "$arch" in
        amd64) termux_arch="x86_64" ;;
        arm64) termux_arch="aarch64" ;;
        armv7) termux_arch="arm" ;;
        *) die "Unsupported Termux architecture: $arch" ;;
    esac

    bin_url="$BASE_URL/alps-termux-$termux_arch"
    dest="$PREFIX/bin/alps"
    dest_pm="$PREFIX/bin/alps-pm"
    tmp="$(mktemp "${TMPDIR:-/tmp}/alps_XXXXXX")"

    info "Downloading alps $LATEST ($termux_arch) for Termux..."
    download_file "$bin_url" "$tmp" || die "Download failed"
    verify_checksum "$tmp" "alps-termux-$termux_arch"
    chmod +x "$tmp"
    rm -f "$dest_pm" "$dest" 2>/dev/null || true
    mv "$tmp" "$dest_pm"
    ln -sf alps-pm "$dest"
    ok "Installed to $dest_pm and symlinked $dest"
    setup_completions "$dest_pm"
}

install_arch_pacman() {
    if ! command -v makepkg >/dev/null 2>&1; then
        warn "makepkg is not installed. Falling back to binary installation."
        return 1
    fi
    info "Arch-based system detected. Attempting installation via makepkg/pacman..."
    
    run_user=""
    if [ "$(id -u)" -eq 0 ]; then
        if [ -n "$SUDO_USER" ]; then
            run_user="$SUDO_USER"
        else
            warn "Running as pure root; makepkg cannot run as root. Falling back to direct binary install."
            return 1
        fi
    fi
    
    tmp_dir=$(mktemp -d "${TMPDIR:-/tmp}/alps-pkg-XXXXXX")
    
    if [ "$(id -u)" -eq 0 ] && [ -n "$run_user" ]; then
        chown -R "$run_user" "$tmp_dir"
    fi
    
    pkgbuild_path="$tmp_dir/PKGBUILD"
    
    info "Downloading PKGBUILD..."
    if ! download_file "$SITE_URL/PKGBUILD" "$pkgbuild_path" 2>/dev/null && \
       ! download_file "https://raw.githubusercontent.com/$REPO/pages/PKGBUILD" "$pkgbuild_path" 2>/dev/null; then
        warn "Could not download PKGBUILD. Falling back to binary installation."
        rm -rf "$tmp_dir"
        return 1
    fi

    # The PKGBUILD pins URLs and checksums to its own pkgver; do not rewrite
    # pkgver alone, which would invalidate the checksums.
    pkgbuild_ver=$(sed -n 's/^pkgver=//p' "$pkgbuild_path" | head -1)
    if [ "$pkgbuild_ver" != "${LATEST#v}" ]; then
        warn "PKGBUILD version ($pkgbuild_ver) does not match latest release ($LATEST). Falling back to binary installation."
        rm -rf "$tmp_dir"
        return 1
    fi

    if [ "$(id -u)" -eq 0 ] && [ -n "$run_user" ]; then
        chown "$run_user:$run_user" "$pkgbuild_path"
    fi

    build_success=0
    info "Running makepkg to build and install alps-pm package..."
    
    if [ "$(id -u)" -eq 0 ] && [ -n "$run_user" ]; then
        if su "$run_user" -c "cd '$tmp_dir' && makepkg -si --noconfirm"; then
            build_success=1
        fi
    else
        if (cd "$tmp_dir" && makepkg -si --noconfirm); then
            build_success=1
        fi
    fi
    
    rm -rf "$tmp_dir"
    
    if [ "$build_success" -eq 1 ]; then
        ok "Successfully installed alps-pm package via pacman!"
        return 0
    else
        warn "makepkg/pacman installation failed. Falling back to binary installation."
        return 1
    fi
}

install_alpine_apk() {
    if ! command -v abuild >/dev/null 2>&1; then
        warn "abuild is not installed (install alpine-sdk). Falling back to binary installation."
        return 1
    fi
    info "Alpine Linux detected. Attempting installation via abuild/apk..."

    run_user=""
    if [ "$(id -u)" -eq 0 ] && [ -n "$SUDO_USER" ]; then
        run_user="$SUDO_USER"
    fi

    key_home="$HOME"
    if [ -n "$run_user" ]; then
        key_home=$(getent passwd "$run_user" 2>/dev/null | cut -d: -f6)
        [ -n "$key_home" ] || key_home="$HOME"
    fi

    # abuild-keygen -n creates <user>-<timestamp>.rsa, not abuild-key.rsa.
    # Check the configured key path instead of regenerating a key every run.
    if ! grep -q '^PACKAGER_PRIVKEY=' "$key_home/.abuild/abuild.conf" 2>/dev/null; then
        info "Configuring abuild keys for ${run_user:-$(id -un)}..."
        if [ -n "$run_user" ]; then
            su "$run_user" -c "HOME='$key_home' ABUILD_USERDIR='$key_home/.abuild' abuild-keygen -a -n" || {
                warn "Could not generate abuild keys for $run_user. Falling back to binary installation."
                return 1
            }
        elif ! abuild-keygen -a -n; then
            warn "Could not generate abuild keys. Falling back to binary installation."
            return 1
        fi
    fi

    # Make sure the abuild public key is trusted even when the key already
    # existed (for example after a key rotation).
    if [ "$(id -u)" -eq 0 ] || [ -n "$SUDO" ]; then
        _key_sudo=""
        [ "$(id -u)" -eq 0 ] || _key_sudo="$SUDO"
        $_key_sudo mkdir -p /etc/apk/keys 2>/dev/null || true
        for pub in "$key_home"/.abuild/*.pub; do
            [ -f "$pub" ] || continue
            $_key_sudo cp -f "$pub" /etc/apk/keys/ 2>/dev/null || true
        done
    fi

    tmp_dir=$(mktemp -d "${TMPDIR:-/tmp}/alps-apk-XXXXXX")
    
    if [ "$(id -u)" -eq 0 ] && [ -n "$run_user" ]; then
        chown -R "$run_user" "$tmp_dir"
    fi

    apkbuild_path="$tmp_dir/APKBUILD"

    info "Downloading APKBUILD..."
    if ! download_file "$SITE_URL/APKBUILD" "$apkbuild_path" 2>/dev/null && \
       ! download_file "https://raw.githubusercontent.com/$REPO/pages/APKBUILD" "$apkbuild_path" 2>/dev/null; then
        warn "Could not download APKBUILD. Falling back to binary installation."
        rm -rf "$tmp_dir"
        return 1
    fi

    apkbuild_ver=$(sed -n 's/^pkgver=//p' "$apkbuild_path" | head -1)
    if [ "$apkbuild_ver" != "${LATEST#v}" ]; then
        warn "APKBUILD version ($apkbuild_ver) does not match latest release ($LATEST). Falling back to binary installation."
        rm -rf "$tmp_dir"
        return 1
    fi

    if [ "$(id -u)" -eq 0 ] && [ -n "$run_user" ]; then
        chown "$run_user:$run_user" "$apkbuild_path"
    fi

    build_success=0
    info "Running abuild to build and install alps-pm..."
    
    if [ "$(id -u)" -eq 0 ] && [ -n "$run_user" ]; then
        su "$run_user" -c "export HOME='$key_home' ABUILD_USERDIR='$key_home/.abuild'; cd '$tmp_dir' && abuild checksum"
    else
        (cd "$tmp_dir" && abuild checksum)
    fi

    if [ "$(id -u)" -eq 0 ]; then
        if [ -z "$run_user" ]; then
            if (cd "$tmp_dir" && abuild -F -i -r); then
                build_success=1
            fi
        else
            if su "$run_user" -c "export HOME='$key_home' ABUILD_USERDIR='$key_home/.abuild'; cd '$tmp_dir' && abuild -i -r"; then
                build_success=1
            fi
        fi
    else
        if (cd "$tmp_dir" && abuild -i -r); then
            build_success=1
        fi
    fi

    rm -rf "$tmp_dir"

    if [ "$build_success" -eq 1 ]; then
        ok "Successfully installed alps-pm package via apk!"
        return 0
    else
        warn "abuild/apk installation failed. Falling back to binary installation."
        return 1
    fi
}

install_debian() {
    if [ "$INSTALL_MODE" = "user" ]; then
        warn "No sudo/root access available on Debian/Ubuntu system. Falling back to user-local binary installation..."
        install_linux
        return 0
    fi

    arch=""
    deb_arch=""
    deb_url=""
    tmp_deb=""
    ver=""
    arch=$(detect_arch)

    case "$arch" in
        amd64) deb_arch="amd64" ;;
        arm64) deb_arch="arm64" ;;
        armv7) deb_arch="armhf" ;;
    esac

    ver="${LATEST#v}"
    deb_url="$BASE_URL/alps_${ver}_${deb_arch}.deb"
    tmp_deb="$(mktemp "${TMPDIR:-/tmp}/alps_XXXXXX.deb")"

    info "Trying .deb package for $arch..."
    if download_file "$deb_url" "$tmp_deb" 2>/dev/null && [ -s "$tmp_deb" ]; then
        verify_checksum "$tmp_deb" "alps_${ver}_${deb_arch}.deb"
        info "Installing .deb..."
        if $SUDO dpkg -i "$tmp_deb" || $SUDO apt-get install -f -y; then
            rm -f "$tmp_deb"
            ok "Installed via dpkg"
            # The .deb installs /usr/local/bin/alps (with completions for alps).
            # Add the alps-pm name to match the other installation methods.
            alps_bin=""
            for dir in /usr/local/bin /usr/bin; do
                if [ -f "$dir/alps" ] && [ ! -e "$dir/alps-pm" ] && [ ! -L "$dir/alps-pm" ]; then
                    $SUDO ln -sf alps "$dir/alps-pm" 2>/dev/null || true
                fi
                if [ -z "$alps_bin" ] && [ -x "$dir/alps" ]; then
                    alps_bin="$dir/alps"
                fi
            done
            if [ -n "$alps_bin" ]; then
                setup_completions "$alps_bin"
            fi
        else
            rm -f "$tmp_deb"
            warn ".deb installation failed. Falling back to binary installation..."
            install_linux
        fi
    else
        rm -f "$tmp_deb"
        warn ".deb not found for this release; falling back to binary"
        install_linux
    fi
}

install_binary() {
    bin_url="$1"
    file_name="$2"
    tmp=""
    dest_alps=""
    dest_alps_pm=""
    tmp="$(mktemp "${TMPDIR:-/tmp}/alps_XXXXXX")"

    info "Downloading $file_name ($LATEST)..."
    download_file "$bin_url" "$tmp" || die "Download failed"
    verify_checksum "$tmp" "$file_name"
    chmod +x "$tmp"

    dest_alps="$BIN_DIR/alps"
    dest_alps_pm="$BIN_DIR/alps-pm"

    if [ "$INSTALL_MODE" = "system" ]; then
        $SUDO mkdir -p "$BIN_DIR"
        info "Installing system-wide to $dest_alps_pm..."
        $SUDO rm -f "$dest_alps_pm" "$dest_alps" 2>/dev/null || true
        if $SUDO mv "$tmp" "$dest_alps_pm"; then
            $SUDO ln -sf alps-pm "$dest_alps"
            ok "Installed system-wide to $dest_alps_pm and created symlink $dest_alps"
            setup_completions "$dest_alps_pm"
        else
            rm -f "$tmp"
            warn "Failed to move binary system-wide. Attempting user-local fallback..."
            INSTALL_MODE="user"
            BIN_DIR="$HOME/.local/bin"
            install_binary "$bin_url" "$file_name"
        fi
    else
        mkdir -p "$BIN_DIR"
        info "Installing to user-local $dest_alps_pm..."
        rm -f "$dest_alps_pm" "$dest_alps" 2>/dev/null || true
        mv "$tmp" "$dest_alps_pm"
        ln -sf alps-pm "$dest_alps"
        ok "Installed to user-local $dest_alps_pm and created symlink $dest_alps"
        setup_path "$BIN_DIR"
        setup_completions "$dest_alps_pm"
    fi
}

install_linux() {
    arch=$(detect_arch)
    install_binary "$BASE_URL/alps-linux-$arch" "alps-linux-$arch"
}

install_macos_bin() {
    arch=$(detect_arch)
    case "$arch" in
        amd64|arm64) ;;
        *) die "Unsupported macOS architecture: $arch" ;;
    esac
    install_binary "$BASE_URL/alps-darwin-$arch" "alps-darwin-$arch"
}

main() {
    if ! command -v curl >/dev/null 2>&1 && ! command -v wget >/dev/null 2>&1; then
        die "Either 'curl' or 'wget' is required to run this installer."
    fi

    printf "\n  ${BOLD}ALPS Installer${RST}\n\n"

    if is_termux; then
        SUDO=""
        INSTALL_MODE="termux"
        info "Environment: Termux (Android)"
        info "Installing to \$PREFIX/bin; no sudo required."
    elif is_macos; then
        detect_privileges
        info "Environment: macOS"
    else
        detect_privileges
    fi

    LATEST=$(get_latest_version)
    validate_version "$LATEST" || die "Could not fetch latest version from GitHub"

    INSTALLED=$(get_installed_version)

    if [ -n "$INSTALLED" ]; then
        if [ "$INSTALLED" = "$LATEST" ]; then
            ok "alps $INSTALLED is already up to date"
            printf "\n"
            exit 0
        fi
        info "Upgrading alps $INSTALLED to $LATEST"
    else
        info "Installing alps $LATEST"
    fi

    if is_termux; then
        install_termux
    elif is_macos; then
        install_macos_bin
    elif is_arch_based; then
        info "Environment: Arch Linux"
        install_arch_pacman || install_linux
    elif is_alpine; then
        info "Environment: Alpine Linux"
        install_alpine_apk || install_linux
    elif is_debian_based; then
        info "Environment: Debian/Ubuntu"
        install_debian
    else
        info "Environment: Linux"
        install_linux
    fi

    printf "\n"
    ok "Done! Run 'alps help' or 'alps-pm help' to get started."
    printf "\n"
}

main
