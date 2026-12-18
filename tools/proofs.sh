#!/bin/sh
# proofs/ の Lean の証明を確かめる（CI の .github/workflows/proofs.yml と同じ）。Lean（lean と lake）が PATH に要る。
#   sh tools/proofs.sh
# - lean-toolchain の版と、PATH の Lean の版が同じか（CI は elan を使わず、決まった版を落として確かめて使う）
# - 証明を抜かしていないか（sorry・admit、新しい公理、コンパイラを信じる native_decide を使っていない）
# - lake build --wfail で、証明が通り、警告もないか
# - モデルの答え（lake exe vectors）が testdata/proofs/compareversions.json と同じか（Go のテストはこのファイルと比べる）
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
lake exe vectors >"$tmp"
if ! cmp -s "$tmp" "$root/testdata/proofs/compareversions.json"; then
  echo "testdata/proofs/compareversions.json is not what the model gives: run" >&2
  echo "  cd proofs && lake exe vectors > ../testdata/proofs/compareversions.json" >&2
  diff "$root/testdata/proofs/compareversions.json" "$tmp" | head -n 20 >&2
  exit 1
fi
echo "ok: proofs build and testdata/proofs/compareversions.json matches the model"
