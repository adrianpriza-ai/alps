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
5cb8575da5209971572e20a28819164274385b483bc55d57ace78fb92fb36fad78c89b38066c4ce1e39ac98d5f091dc35d507f8820dbb17e4900804490999f25  alps-linux-amd64
e35b52a9dc4dd9d883cb7444d7227404e787120d93c2cae371969520f0a8b34a75b1175e51a41f6dfecf75a770bc05c4e4207bef7cd6412cce94a0fd811e5b6f  SHA256SUMS
46e53dd3a005e417290f3c3b6d2c02606a94ea31d3731c3e18a6ad96cf34f5f240b59b10fdc587e1830354a5b7cc1803041237fea15af6cc67cfae49b6c78536  LICENSE
"
	;;
aarch64)
	_bin_arch="arm64"
	source="alps-linux-arm64::$_url/alps-linux-arm64
	SHA256SUMS::$_url/SHA256SUMS
	LICENSE::https://raw.githubusercontent.com/adrianpriza-ai/alps/v$pkgver/LICENSE"
	sha512sums="
3f3c9695977fc809488a3d67ccf449a743c6b7e209ba0dcd57beba255f1d6722251526cc8eb6c9d0812e604b4e244f9e039534682c9fa0215efb0307988befeb  alps-linux-arm64
e35b52a9dc4dd9d883cb7444d7227404e787120d93c2cae371969520f0a8b34a75b1175e51a41f6dfecf75a770bc05c4e4207bef7cd6412cce94a0fd811e5b6f  SHA256SUMS
46e53dd3a005e417290f3c3b6d2c02606a94ea31d3731c3e18a6ad96cf34f5f240b59b10fdc587e1830354a5b7cc1803041237fea15af6cc67cfae49b6c78536  LICENSE
"
	;;
armv7)
	_bin_arch="armv7"
	source="alps-linux-armv7::$_url/alps-linux-armv7
	SHA256SUMS::$_url/SHA256SUMS
	LICENSE::https://raw.githubusercontent.com/adrianpriza-ai/alps/v$pkgver/LICENSE"
	sha512sums="
39b4ceedf41fc1859abe2ce022cce27853e4dc744f8465c3c12f1bd47d460f496ee1a145fc491c01d80b9849d6d8f2e62f081c292b9a8f8b21e5270b17f91b71  alps-linux-armv7
e35b52a9dc4dd9d883cb7444d7227404e787120d93c2cae371969520f0a8b34a75b1175e51a41f6dfecf75a770bc05c4e4207bef7cd6412cce94a0fd811e5b6f  SHA256SUMS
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
