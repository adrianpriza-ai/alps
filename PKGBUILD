# Maintainer: adrianpriza-ai <coreygit1@gmail.com>

pkgname=alps-pm
pkgver=1.2.2
pkgrel=1
pkgdesc="A unified frontend for Linux package managers (Advanced Linux Package System)"
arch=('x86_64' 'aarch64' 'armv7h')
url="https://github.com/adrianpriza-ai/alps"
license=('MIT')
depends=('pacman')
provides=('alps')
conflicts=('alps')
optdepends=(
    'git: required for AUR makepkg fallback'
    'base-devel: required for AUR makepkg fallback'
    'yay: preferred AUR helper'
    'coreutils: alps-more entries (mkdir, cp, chmod, gzip, ln)'
    'tar: alps-more entries using .tar.gz/.tar.xz/.tar.bz2 archives'
    'unzip: alps-more entries using .zip archives'
    'bash: running alps-more entry scripts'
    'fakeroot: alps-more entries requiring fakeroot'
    'jq: alps-more installed package completion'
    'systemd: alps-more entries managing systemd services'
    'shadow: alps-more entries using useradd/userdel'
)

source=("LICENSE::${url}/raw/v${pkgver}/LICENSE")
sha256sums=('a3b76312ec1f74e40749933f2370d08c647d57886edb2981fb65a60f44491577')

source_x86_64=(
  "alps-linux-amd64::${url}/releases/download/v${pkgver}/alps-linux-amd64"
  "SHA256SUMS::${url}/releases/download/v${pkgver}/SHA256SUMS"
)
source_aarch64=(
  "alps-linux-arm64::${url}/releases/download/v${pkgver}/alps-linux-arm64"
  "SHA256SUMS::${url}/releases/download/v${pkgver}/SHA256SUMS"
)
source_armv7h=(
  "alps-linux-armv7::${url}/releases/download/v${pkgver}/alps-linux-armv7"
  "SHA256SUMS::${url}/releases/download/v${pkgver}/SHA256SUMS"
)

sha256sums_x86_64=('3b6f4554c6445747a48645353038136ffc731cdb7bdddeadc31781165754a122'
                   'd10318cc41af7f4d234bb3c11240efba1c7485c336329fb84282ddddbd1b8fa5')
sha256sums_aarch64=('17c45daf8e4b99021af692fca13e8b6814d54769335dec62e174a87eef6b10ce'
                    'd10318cc41af7f4d234bb3c11240efba1c7485c336329fb84282ddddbd1b8fa5')
sha256sums_armv7h=('f01714cb4e9cfd0ac9acc73568c0818edbde479962a62aa4e4e31caffad28461'
                   'd10318cc41af7f4d234bb3c11240efba1c7485c336329fb84282ddddbd1b8fa5')

generate_completions() {
  local src="$1" dest="$2"
  local tmp shell

  tmp=$(mktemp -d) || return 0
  cp "$src" "$tmp/alps-pm"
  chmod +x "$tmp/alps-pm"
  ln -s alps-pm "$tmp/alps"

  for shell in bash fish zsh; do
    if ! "$tmp/alps" completion "$shell" > "$tmp/alps.$shell" 2>/dev/null; then
      warning "Could not generate $shell completions for $CARCH (cross-architecture build?)"
      continue
    fi
    case "$shell" in
      bash)
        sed 's/^complete -F _alps_completions alps$/complete -F _alps_completions alps alps-pm/' \
          "$tmp/alps.bash" > "$tmp/alps.bash.pm"
        install -Dm644 "$tmp/alps.bash.pm" "$dest/usr/share/bash-completion/completions/alps"
        ln -sf alps "$dest/usr/share/bash-completion/completions/alps-pm"
        ;;
      fish)
        install -Dm644 "$tmp/alps.fish" "$dest/usr/share/fish/vendor_completions.d/alps.fish"
        sed 's/-c alps /-c alps-pm /g' "$tmp/alps.fish" \
          > "$dest/usr/share/fish/vendor_completions.d/alps-pm.fish"
        ;;
      zsh)
        sed '1s/^#compdef alps$/#compdef alps alps-pm/' "$tmp/alps.zsh" \
          > "$tmp/_alps"
        install -Dm644 "$tmp/_alps" "$dest/usr/share/zsh/site-functions/_alps"
        ;;
    esac
  done

  rm -rf "$tmp"
}

package() {
  local binary
  case "$CARCH" in
    x86_64)  binary="alps-linux-amd64" ;;
    aarch64) binary="alps-linux-arm64" ;;
    armv7h)  binary="alps-linux-armv7" ;;
    *) echo "Unsupported architecture: $CARCH" >&2; return 1 ;;
  esac

  install -Dm755 "$srcdir/$binary" "$pkgdir/usr/bin/alps-pm"
  ln -sf alps-pm "$pkgdir/usr/bin/alps"
  install -Dm644 "$srcdir/LICENSE" "$pkgdir/usr/share/licenses/$pkgname/LICENSE"

  generate_completions "$srcdir/$binary" "$pkgdir"
}
