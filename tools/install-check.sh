#!/bin/sh
# install.sh が最新のリリースを落として置けるかを、CI で確かめる（macOS は shasum、Linux は sha256sum の道を通る）。
#   sh tools/install-check.sh DIR    # DIR の下（空のディレクトリ）に入れる。ネットワークと、証明を読める GH_TOKEN が要る
# Linux は ci.yml の install-script（毎回）、macOS は install-macos.yml（install.sh を変えたときと週 1 回）から動かす。
set -eu
dir=${1:?usage: sh tools/install-check.sh DIR}
cd "$(dirname "$0")/.."

# 前の決まった名前（.kiroku.new）に置いたリンクの先には書かないこと、一時ファイルを残さないこと、755 で置くことも確かめる
echo "== install"
mkdir -p "$dir/bin"
ln -s "$dir/victim" "$dir/bin/.kiroku.new"
# トークンは渡さない（利用者がふつうに入れるときと同じ道）
env -u GH_TOKEN KIROKU_INSTALL_DIR="$dir/bin" sh install.sh
"$dir/bin/kiroku" --version
test ! -e "$dir/victim"
test -z "$(find "$dir/bin" -name '.kiroku.*' ! -name .kiroku.new)"
test -n "$(find "$dir/bin/kiroku" -perm 0755)"

# 出どころの証明（gh attestation verify）を必ず確かめる道。gh はランナーに入っている
echo "== install (attestation required)"
KIROKU_REQUIRE_ATTESTATION=1 KIROKU_INSTALL_DIR="$dir/bin-attested" sh install.sh
"$dir/bin-attested/kiroku" --version
