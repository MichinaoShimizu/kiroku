#!/bin/sh
# proofs/ の Lean の証明を確かめる（CI の .github/workflows/proofs.yml と同じ）。Lean（lean と lake）が PATH に要る。
#   sh tools/proofs.sh
# - lean-toolchain の版と、PATH の Lean の版が同じか（CI は elan を使わず、決まった版を落として確かめて使う）
# - 証明を抜かしていないか（sorry・admit、新しい公理、コンパイラを信じる native_decide を使っていない）
# - lake build --wfail で、証明が通り、警告もないか
# - モデルの答え（lake exe vectors <名前>）が testdata/proofs/ の JSON と同じか（Go のテストはこれらと比べる）
set -eu
root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root/proofs"

want=$(sed -n 's#^leanprover/lean4:v\([0-9.]*\)$#\1#p' lean-toolchain)
have=$(lean --version | sed -n 's/^Lean (version \([0-9.]*\),.*/\1/p')
if [ -z "$want" ] || [ "$want" != "$have" ]; then
  echo "lean-toolchain wants Lean ${want:-?}, but lean on PATH is ${have:-?}" >&2
  exit 1
fi

if grep -rnwE 'sorry|admit|native_decide|axiom' --include='*.lean' . | grep -v '^\./\.lake/'; then
  echo "proofs/ must not skip proofs (sorry, admit), add axioms or trust the compiler (native_decide)" >&2
  exit 1
fi

lake build --wfail

tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
for v in versions:compareversions replies:replies segments:segments prompttimes:prompttimes; do
  name=${v%%:*}
  file=$root/testdata/proofs/${v#*:}.json
  lake exe vectors "$name" >"$tmp"
  if ! cmp -s "$tmp" "$file"; then
    echo "testdata/proofs/${v#*:}.json is not what the model gives: run" >&2
    echo "  cd proofs && lake exe vectors $name > ../testdata/proofs/${v#*:}.json" >&2
    diff "$file" "$tmp" | head -n 20 >&2
    exit 1
  fi
done
echo "ok: proofs build and testdata/proofs/ matches the models"
