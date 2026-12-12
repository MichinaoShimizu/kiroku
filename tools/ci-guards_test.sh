#!/bin/sh
# CI とリリースの守り（ワークフローに書いたもの）のテスト。ネットワークには出ない。tools/check.sh と CI（release-dry-run）から動かす。
#   sh tools/ci-guards_test.sh
# - tools/on-main.sh: タグのコミットが main にあるときだけ通す（一時ディレクトリの git リポジトリで試す）
# - release.yml の release ジョブが、GoReleaser より前に tools/on-main.sh を動かす
# - shellcheck を、マージに要るジョブ（ci.yml の release-dry-run）で、tools/check.sh と同じ引数で動かす
set -u
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export LC_ALL=C

fails=0
fail() { printf 'FAIL: %s\n' "$*"; fails=$((fails + 1)); }
ok() { printf 'ok: %s\n' "$*"; }

# job FILE NAME: ワークフローの jobs の下の NAME の節（次のジョブの名前の行の手前まで）
job() {
  awk -v name="  $2:" '
    $0 == name { on = 1; print; next }
    on && /^  [A-Za-z0-9_-]+:/ { exit }
    on { print }
  ' "$1"
}

# --- tools/on-main.sh ---
if [ ! -f "$here/on-main.sh" ]; then
  fail "tools/on-main.sh is missing"
else
  repo=$tmp/repo
  git init -q -b main "$repo"
  g() { git -C "$repo" -c user.name=t -c user.email=t@example.invalid -c commit.gpgsign=false "$@"; }
  g commit -q --allow-empty -m one
  g commit -q --allow-empty -m two
  g update-ref refs/remotes/origin/main HEAD
  onmain=$(g rev-parse HEAD)
  old=$(g rev-parse HEAD~1)
  g checkout -q -b side
  g commit -q --allow-empty -m side
  side=$(g rev-parse HEAD)
  run() { (cd "$repo" && sh "$here/on-main.sh" "$@") >"$tmp/out" 2>&1; }
  if run "$onmain"; then ok "the tip of main passes"; else fail "the tip of main is refused: $(cat "$tmp/out")"; fi
  if run "$old"; then ok "an older commit on main passes"; else fail "an older commit on main is refused: $(cat "$tmp/out")"; fi
  if run "$side"; then fail "a commit not on main passes"; else ok "a commit not on main is refused"; fi
  if run; then fail "HEAD (on a side branch) passes"; else ok "HEAD defaults to the checked-out commit and is refused off main"; fi
  if run "$onmain" refs/remotes/origin/missing; then fail "passes without the main ref"; else ok "fails when main was not fetched"; fi
  g checkout -q main
  if run; then ok "HEAD on main passes"; else fail "HEAD on main is refused: $(cat "$tmp/out")"; fi
fi

# --- release.yml: release ジョブは、GoReleaser より前に main にあるかを確かめる ---
rel=$(job "$root/.github/workflows/release.yml" release)
guard=$(printf '%s\n' "$rel" | grep -n 'sh tools/on-main.sh' | head -n 1 | cut -d: -f1)
gor=$(printf '%s\n' "$rel" | grep -n 'goreleaser/goreleaser-action@' | head -n 1 | cut -d: -f1)
if [ -n "$guard" ] && [ -n "$gor" ] && [ "$guard" -lt "$gor" ]; then
  ok "release.yml checks that the tagged commit is on main before GoReleaser"
else
  fail "release.yml's release job doesn't run tools/on-main.sh before GoReleaser"
fi
if printf '%s\n' "$rel" | grep -q 'fetch-depth: 0'; then ok "release.yml fetches main's history"; else fail "release.yml's checkout has no fetch-depth: 0"; fi

# --- ci.yml: shellcheck はマージに要るジョブで、tools/check.sh と同じ引数 ---
args=$(sed -n 's/^  shellcheck \(install\.sh .*\)$/\1/p' "$here/check.sh")
if [ -z "$args" ]; then
  fail "could not read shellcheck's arguments from tools/check.sh"
elif job "$root/.github/workflows/ci.yml" release-dry-run | grep -qF "run: shellcheck $args"; then
  ok "shellcheck runs in release-dry-run (a required check) with tools/check.sh's arguments"
else
  fail "ci.yml's release-dry-run (a required check) doesn't run: shellcheck $args"
fi

if [ "$fails" -gt 0 ]; then
  printf '%d failed\n' "$fails"
  exit 1
fi
echo "ci-guards: all passed"
