# Contributor: adrianpriza-ai <coreygit1@gmail.com>
# Maintainer: adrianpriza-ai <coreygit1@gmail.com>

pkgname=alps-pm
pkgver=1.2.2
pkgrel=1
pkgdesc="A unified frontend for Linux package managers (Advanced Linux Package System)"
url="https://github.com/adrianpriza-ai/alps"
arch="x86_64 aarch64 armv7"
license="MIT"
depends=""
options="!strip"

_url="https://github.com/adrianpriza-ai/alps/releases/download/v$pkgver"

case "$CARCH" in
x86_64)
	_bin_arch="amd64"
	source="alps-linux-amd64::$_url/alps-linux-amd64
	SHA256SUMS::$_url/SHA256SUMS
	LICENSE::https://raw.githubusercontent.com/adrianpriza-ai/alps/v$pkgver/LICENSE"
	sha512sums="
91aa6e80a3c13167cb989136e24945dc7bb308e8a2619efb1b47f9546fea959c00a2b9328c972123de8d4c975399d0eb8d99787982490bd872ebcb1dc62b9afb  alps-linux-amd64
d636e5ed9f3d71acba25a947351c2205999e52494ae226f524ee1c31924952f2a03efadbaaeb20dc20ee6550a5f2930d612518d77b91dd4d6cda3757cbacc9b3  SHA256SUMS
46e53dd3a005e417290f3c3b6d2c02606a94ea31d3731c3e18a6ad96cf34f5f240b59b10fdc587e1830354a5b7cc1803041237fea15af6cc67cfae49b6c78536  LICENSE
"
	;;
aarch64)
	_bin_arch="arm64"
	source="alps-linux-arm64::$_url/alps-linux-arm64
	SHA256SUMS::$_url/SHA256SUMS
	LICENSE::https://raw.githubusercontent.com/adrianpriza-ai/alps/v$pkgver/LICENSE"
	sha512sums="
1f824deb7828f20aa4f843494499c0bfb617712faae14e410f8502ffc7129229aa989977e51903e11261098e4fbe43ee7e026f7e10d72f7a8ecc3424f5f67915  alps-linux-arm64
d636e5ed9f3d71acba25a947351c2205999e52494ae226f524ee1c31924952f2a03efadbaaeb20dc20ee6550a5f2930d612518d77b91dd4d6cda3757cbacc9b3  SHA256SUMS
46e53dd3a005e417290f3c3b6d2c02606a94ea31d3731c3e18a6ad96cf34f5f240b59b10fdc587e1830354a5b7cc1803041237fea15af6cc67cfae49b6c78536  LICENSE
"
	;;
armv7)
	_bin_arch="armv7"
	source="alps-linux-armv7::$_url/alps-linux-armv7
	SHA256SUMS::$_url/SHA256SUMS
	LICENSE::https://raw.githubusercontent.com/adrianpriza-ai/alps/v$pkgver/LICENSE"
	sha512sums="
3a608e9aa101a3843c71b003963f81e72fc3e321a6c97a885e56da91fa87f108c860672f164ec6f6867ccf976940a28cc023fbc0e306b41be3b32ae05196e962  alps-linux-armv7
d636e5ed9f3d71acba25a947351c2205999e52494ae226f524ee1c31924952f2a03efadbaaeb20dc20ee6550a5f2930d612518d77b91dd4d6cda3757cbacc9b3  SHA256SUMS
46e53dd3a005e417290f3c3b6d2c02606a94ea31d3731c3e18a6ad96cf34f5f240b59b10fdc587e1830354a5b7cc1803041237fea15af6cc67cfae49b6c78536  LICENSE
"
	;;
*) die "Unsupported architecture: $CARCH" ;;
esac

check() {
	mkdir -p "$tmpdir"
	cp "$srcdir/alps-linux-$_bin_arch" "$tmpdir/alps-check"
	chmod +x "$tmpdir/alps-check"
	"$tmpdir/alps-check" --version
}

generate_completions() {
	local src="$1" dest="$2" tmp shell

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
	install -Dm755 "$srcdir/alps-linux-$_bin_arch" "$pkgdir/usr/bin/alps-pm"
	ln -sf alps-pm "$pkgdir/usr/bin/alps"
	install -Dm644 "$srcdir/LICENSE" "$pkgdir/usr/share/licenses/$pkgname/LICENSE"

	generate_completions "$srcdir/alps-linux-$_bin_arch" "$pkgdir"
}
