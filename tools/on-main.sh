#!/bin/sh
# リリースするコミットが main に入っているかを確かめる（release.yml の release ジョブが、GoReleaser より前に動かす）。
# v で始まるタグは main にないコミットにも打てるので、main に入っていないコミットはリリースしない。
#   sh tools/on-main.sh [COMMIT] [MAIN_REF]
# COMMIT は既定で HEAD（取り出したタグのコミット。tag.yml から呼ばれたときの GITHUB_SHA は main の push のコミットなので使わない）、
# MAIN_REF は既定で refs/remotes/origin/main（actions/checkout の fetch-depth: 0 で取ってある）。
set -eu
commit=${1:-HEAD}
main=${2:-refs/remotes/origin/main}
if ! git rev-parse --verify --quiet "$main^{commit}" >/dev/null; then
  echo "::error::$main was not fetched; not releasing" >&2
  exit 1
fi
sha=$(git rev-parse --verify "$commit^{commit}")
if ! git merge-base --is-ancestor "$sha" "$main"; then
  echo "::error::the commit to release ($sha) is not on main; not releasing" >&2
  exit 1
fi
echo "$sha is on main"
