#!/bin/sh
# CI（.github/workflows/ci.yml）と同じチェックを手元でまとめて回す。PR を出す前に使う。
#   sh tools/check.sh          # gofmt・go vet・staticcheck・govulncheck・go test・changes/ の断片・verify-release.sh と ci-guards のテスト・go build・Lean の証明・shellcheck
#   sh tools/check.sh --e2e    # それに加えて、画面の e2e（smoke.mjs・xss.mjs・serve.mjs。Node と Playwright が必要）
# staticcheck と govulncheck の版は ci.yml から読む（版を上げるときは ci.yml だけを書き換える）。
# 途中で失敗しても最後まで回し、失敗したものを最後に並べて 1 で終わる。
set -u
root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root" || exit 1

e2e=
case "${1:-}" in
  --e2e) e2e=1 ;;
  "") ;;
  *) echo "usage: sh tools/check.sh [--e2e]" >&2; exit 2 ;;
esac

ci=.github/workflows/ci.yml
staticcheck=$(grep -o 'honnef.co/go/tools/cmd/staticcheck@[^ ]*' "$ci" | head -n 1)
govulncheck=$(grep -o 'golang.org/x/vuln/cmd/govulncheck@[^ ]*' "$ci" | head -n 1)
if [ -z "$staticcheck" ] || [ -z "$govulncheck" ]; then
  echo "could not read the staticcheck or govulncheck version from $ci" >&2
  exit 1
fi
toolchain=$(go env GOVERSION) || exit 1

# e2e の「今」（KIROKU_FAKE_NOW）。渡されなければ CI と同じ決まった時刻を ci.yml から読む。
# 未来の時刻は、ほかのチェックを回す前に断る（kiroku が 1 日より先の時刻を捨て、ダミーデータの一部が消える。tools/screenshots/fakenow.py）
if [ -n "$e2e" ]; then
  if [ -z "${KIROKU_FAKE_NOW:-}" ]; then
    KIROKU_FAKE_NOW=$(sed -n 's/^ *KIROKU_FAKE_NOW: *"\{0,1\}\([^" ]*\)"\{0,1\} *$/\1/p' "$ci" | head -n 1)
  fi
  if [ -z "$KIROKU_FAKE_NOW" ]; then
    echo "could not read KIROKU_FAKE_NOW from $ci" >&2
    exit 1
  fi
  python3 -I tools/screenshots/fakenow.py "$KIROKU_FAKE_NOW" || exit 2
fi

failed=
step() {
  name=$1
  shift
  printf '\n== %s\n' "$name"
  if "$@"; then
    echo "ok"
  else
    echo "FAIL: $name"
    failed="$failed $name"
  fi
}

gofmt_clean() {
  # go.mod の toolchain の gofmt を使う（PATH の gofmt は古い Go のことがあり、整え方が CI と違う。Go 1.27 で表の揃え方が変わった）
  out=$("$(go env GOROOT)/bin/gofmt" -l .) || return 1
  [ -z "$out" ] && return 0
  echo "$out"
  return 1
}

shellcheck_scripts() {
  if ! command -v shellcheck >/dev/null 2>&1; then
    echo "shellcheck is not installed: skipped (CI runs it)"
    return 0
  fi
  # CI（ci.yml の release-dry-run）と同じ引数。CI はランナーに入っている shellcheck（ubuntu-24.04 では 0.9.0）を使う。
  # 0.11 は SC2015（A && B || C）などを出さないことがあるので、版が違えば CI で初めて落ちることがある
  ver=$(shellcheck --version | sed -n 's/^version: //p')
  case "$ver" in
    0.9.* | 0.10.*) ;;
    *) echo "note: shellcheck $ver here; CI's older shellcheck can report more (for example SC2015)" ;;
  esac
  shellcheck install.sh tools/*.sh tools/*/*.sh .claude/hooks/*.sh
}

# changes/ の断片の名前と中身（CI の release-dry-run と同じ）と、それをまとめる tools/changelog.sh・next-version.sh のテスト
changelog() {
  sh tools/changelog.sh --check || return 1
  if out=$(sh tools/changelog_test.sh 2>&1); then
    printf '%s\n' "$out" | tail -n 1
    return 0
  fi
  printf '%s\n' "$out" | grep -v '^ok: '
  return 1
}

# tools/verify-release.sh のテスト（偽の curl と gh で動かす。ネットワークには出ない）
verify_release_test() {
  if out=$(sh tools/verify-release_test.sh 2>&1); then
    printf '%s\n' "$out" | tail -n 1
    return 0
  fi
  printf '%s\n' "$out" | grep -v '^ok: '
  return 1
}

# CI とリリースの守りのテスト（tools/on-main.sh と、release.yml・ci.yml の並び。一時ディレクトリの git で動かす）
ci_guards_test() {
  if out=$(sh tools/ci-guards_test.sh 2>&1); then
    printf '%s\n' "$out" | tail -n 1
    return 0
  fi
  printf '%s\n' "$out" | grep -v '^ok: '
  return 1
}

# proofs/ の Lean の証明（CI の proofs.yml と同じ）。Lean が入っていなければ飛ばす（CI は proofs/ を変えた PR で動かす）
proofs() {
  if ! command -v lake >/dev/null 2>&1; then
    echo "Lean is not installed: skipped (CI runs it when proofs/ or testdata/proofs/ change)"
    return 0
  fi
  sh tools/proofs.sh
}

build() {
  out=$(mktemp -d) || return 1
  go build -o "$out/kiroku" .
  rc=$?
  rm -rf "$out"
  return $rc
}

# CI の e2e ジョブと同じ流れ。CHROMIUM があればその Chromium を使う（Playwright の Chromium を取ってこられない環境向け）。
# ダミーデータとブラウザの時計は、CI と同じ決まった時刻（KIROKU_FAKE_NOW。ci.yml から読む）を「今」にする（走らせた日付や時刻で結果が変わらないように）。
# ほかの時刻で試すときは KIROKU_FAKE_NOW を渡す（読むのはファイルの初めのほう）
e2e_run() {
  if [ ! -d tools/screenshots/node_modules/playwright ]; then
    echo "Playwright is not installed: run (cd tools/screenshots && npm ci --ignore-scripts && npx playwright install chromium)"
    return 1
  fi
  export KIROKU_FAKE_NOW
  echo "KIROKU_FAKE_NOW=$KIROKU_FAKE_NOW"
  work=$(mktemp -d) || return 1
  # 書体を CI に寄せる。CI の Ubuntu のランナーには Inter・Roboto・JetBrains Mono がなく、画面は Arial の代わりの Liberation Sans
  # （playwright install --with-deps が入れる）と DejaVu Sans Mono で出る。手元にそれらの書体があると、文字の幅が変わって折り返しや
  # はみ出しの確かめが CI と食い違うので、ブラウザ（node が起こす Chromium）にだけ、システムの設定にそれらを使わない設定を足した
  # fontconfig を渡す（Linux だけに効く。Liberation Sans まで外すと DejaVu Sans になり、CI の時刻でも月のマスの数がはみ出す）
  cat >"$work/fonts.conf" <<'FONTS'
<?xml version="1.0"?>
<!DOCTYPE fontconfig SYSTEM "urn:fontconfig:fonts.dtd">
<fontconfig>
  <include ignore_missing="yes">/etc/fonts/fonts.conf</include>
  <selectfont>
    <rejectfont>
      <pattern><patelt name="family"><string>Inter</string></patelt></pattern>
      <pattern><patelt name="family"><string>Inter Display</string></patelt></pattern>
      <pattern><patelt name="family"><string>Roboto</string></patelt></pattern>
      <pattern><patelt name="family"><string>JetBrains Mono</string></patelt></pattern>
    </rejectfont>
  </selectfont>
</fontconfig>
FONTS
  sh tools/screenshots/run.sh --html "$work/kiroku.html" &&
    FONTCONFIG_FILE="$work/fonts.conf" node tools/screenshots/smoke.mjs "$work/kiroku.html" &&
    python3 -I tools/screenshots/hostile.py "$work/hostile" &&
    TZ=UTC go run ./tools/html --no-open --sources claude --claude-root "$work/hostile/fx/projects" --week 2026-10-05 -o "$work/xss.html" &&
    FONTCONFIG_FILE="$work/fonts.conf" node tools/screenshots/xss.mjs "$work/xss.html" &&
    go build -o "$work/kiroku" . &&
    python3 -I tools/screenshots/gen.py "$work/gen" >/dev/null &&
    FONTCONFIG_FILE="$work/fonts.conf" node tools/screenshots/serve.mjs "$work/kiroku" "$work/gen"
  rc=$?
  rm -rf "$work"
  return $rc
}

step gofmt gofmt_clean
step vet go vet ./...
step staticcheck env GOTOOLCHAIN="$toolchain" go run "$staticcheck" ./...
step govulncheck env GOTOOLCHAIN="$toolchain" go run "$govulncheck" ./...
step test go test ./...
step changelog changelog
step verify-release verify_release_test
step ci-guards ci_guards_test
step build build
step proofs proofs
step seclint go run ./tools/seclint
step shellcheck shellcheck_scripts
if [ -n "$e2e" ]; then
  step e2e e2e_run
fi

echo
if [ -n "$failed" ]; then
  echo "failed:$failed"
  exit 1
fi
echo "all checks passed"
