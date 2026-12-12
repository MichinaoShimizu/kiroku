#!/bin/sh
# ダミーデータを作り、kiroku の HTML を出力して、docs のスクリーンショットを撮り直す。
#   sh tools/screenshots/run.sh
#   sh tools/screenshots/run.sh --html <出力先.html>   # ダミーデータの HTML だけを作る（git のリポジトリは一時ディレクトリごと消えるので、コミットのリンクは開けない）
# 必要なもの: Go、Python 3、git、Node.js と Playwright（このディレクトリで npm ci --ignore-scripts。版は package.json で固定）
# KIROKU_FAKE_NOW（例: 2026-10-14T15:00:00+09:00）を渡すと、今ではなくその時刻を「今」としてダミーデータを作る（e2e は決まった時刻で回す）。
# 今より先の時刻は断る（kiroku が 1 日より先の時刻を捨て、ダミーデータの一部が消えるため。fakenow.py）
# KIROKU_REPO（例: github.com/your-org/kiroku）を渡すと、画面のいちばん下のリンク（GitHub・その版のリリース）をそのリポジトリに向ける
# （社内のサーバにデモを置くとき。形は HOST/OWNER/REPO）
set -eu
here=$(cd "$(dirname "$0")" && pwd)
root=$(cd "$here/../.." && pwd)
ldflags=""
if [ -n "${KIROKU_REPO:-}" ]; then
  # 形を確かめてから -X に渡す（空白や - で始まる部分があると、go build のオプションと取り違える）
  case "$KIROKU_REPO" in *[!A-Za-z0-9._/-]*) KIROKU_REPO=- ;; esac # 改行や空白などがあれば、下で必ず断る
  if ! printf '%s\n' "$KIROKU_REPO" | grep -Eqx '[A-Za-z0-9][A-Za-z0-9.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*/[A-Za-z0-9][A-Za-z0-9_.-]*'; then
    echo "KIROKU_REPO は HOST/OWNER/REPO の形にしてください（例: github.com/your-org/kiroku）" >&2
    exit 1
  fi
  ldflags="-X github.com/MichinaoShimizu/kiroku/internal/cli.releaseRepo=$KIROKU_REPO"
fi
# 未来の時刻・時差のない時刻は、作り始める前に断る（わけは fakenow.py）
if [ -n "${KIROKU_FAKE_NOW:-}" ]; then
  python3 -I "$here/fakenow.py" "$KIROKU_FAKE_NOW"
fi
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
python3 "$here/gen.py" "$work"
python3 "$here/mkgit.py" "$work"
# gen.py は日本時間で作るので、日ごとの集計も日本時間で区切る。--html（デモ）では、どこから開いてもこの時計で見せる
if [ "${1:-}" = "--html" ]; then demo=1; else demo=; fi
# 読むのはダミーデータだけ。自分の履歴や kiroku archive の写しを混ぜないよう、読む場所をすべて一時ディレクトリに向け、
# 場所を変えるオプションのない Kiro IDE（v1.0 より前）のためにホームも替える（go のキャッシュはそのままにしたいので、先にビルドする）
(cd "$root" && go build -ldflags "$ldflags" -o "$work/kiroku" ./tools/html)
(cd "$work" && HOME="$work/home" TZ=Asia/Tokyo KIROKU_LANG="" KIROKU_DEMO=$demo ./kiroku --no-open --sources claude,codex,kiro \
  --claude-root "$work/home/.claude/projects" --codex-home "$work/home/.codex" --kiro-home "$work/home/.kiro" \
  --crew-home "$work/home/.kiro/crew" --kiro-cli-db "$work/none.sqlite3" --archive-dir "$work/archive" -o "$work/kiroku.html")
if [ "${1:-}" = "--html" ]; then # ダミーデータの HTML だけを作る（利用者目線のテストなどに使う）
  cp "$work/kiroku.html" "${2:?出力先の HTML を指定してください}"
  echo "${2} を作りました"
  exit 0
fi
node "$here/capture.mjs" "$work/kiroku.html" "$root/docs"
echo "docs/screenshot.png・docs/summary.png・docs/sum-*.png・docs/worth.png・docs/session.png・docs/og.png を更新しました"
# README の先頭の動き（docs/demo.gif）。動画を撮り、選ぶ間のちらつきを切り落として GIF にする。ffmpeg がなければ飛ばす
if ! command -v ffmpeg >/dev/null 2>&1; then
  echo "ffmpeg がないので docs/demo.gif は撮り直しませんでした"
  exit 0
fi
mkdir "$work/video"
# demo.mjs は「動画のパス 切り落とす秒数」を 1 行で出す（パスは mktemp の一時ディレクトリなので空白を含まない）
# shellcheck disable=SC2046
set -- $(node "$here/demo.mjs" "$work/kiroku.html" "$work/video")
# 幅 880・10 fps・96 色で 5MB ほどに収める（README で読める大きさと、リポジトリの重さの釣り合い）
ffmpeg -v error -y -ss "$2" -i "$1" -filter_complex \
  "fps=10,scale=880:-1:flags=lanczos,split[a][b];[a]palettegen=max_colors=96:stats_mode=diff[p];[b][p]paletteuse=dither=none:diff_mode=rectangle" \
  "$root/docs/demo.gif"
echo "docs/demo.gif を更新しました"
