---
kind: log
category: privacy
keywords: [serve-cache, diskcache, --no-cache, KIROKU_CACHE_DIR, XDG_CACHE_HOME, openDiskCache, removeDiskCache]
---

# [kiroku] kiroku serve saves what it read to a disk cache by default, unlike the opt-in archive

> A past observation, not a decision. It binds nothing.

## What happened

- C1 2026-11-28 Still true: `kiroku serve` saves the Claude Code and Codex sessions it read (prompts, replies and file paths included) to `serve-cache` in kiroku's cache folder (`0600` in a `0700` folder) and the next start reads only conversations whose files changed. It is on unless `--no-cache` is given; `--no-cache` neither reads nor writes it and deletes it. History: [PR #591](https://github.com/MichinaoShimizu/kiroku/pull/591) / Now: `internal/cli/diskcache.go` `openDiskCache`, `removeDiskCache`
- C2 2026-12-10 Still true: the maintainer chose, in the 2026-12 quality audit, to keep the cache on by default and to record why. In the same change, `KIROKU_CACHE_DIR` holds the cache in a `kiroku` folder inside it (only that folder is made `0700`), and a cache folder that is a symbolic link is not used. History: the 2026-12 quality audit / Now: `internal/cli/diskcache.go` `cacheDir`, `cacheFolder`, [SECURITY.md](../../SECURITY.md) "The cache of read history"

## Reason

Documented (description, AI): the cache exists for start time. PR #591 measured a year of synthetic history read in 0.12 s instead of 0.78 s, and on 774 MB of prompt-heavy synthetic history the next start loaded in 1.7 s instead of 7.7-9.7 s.

Why it may be on by default when the archive ([DL-7](0007-opt-in-history-copies.md)) must be opt-in, as recorded for C2: the archive keeps copies of history an agent deletes, so it can outlive conversations the user deleted on purpose. The cache is rewritten from the history as it is now (a conversation whose file is gone drops out at the next write), never holds conversations kiroku hides, is deleted when kiroku could not check which those are, and is deleted by `--no-cache`. It holds nothing that the history it was read from doesn't hold.

## People involved

From the PR records; not necessarily who decided.

- PR #591: merged 2026-11-28 (commit `03652f5`)
- C2: the maintainer, in the 2026-12 quality audit

## Open questions

- A conversation deleted while `kiroku serve` is not running stays in the cache until the next `kiroku serve` writes it again (or `--no-cache`). Is that acceptable for a cache that is on by default? (ask @MichinaoShimizu)
- Should `kiroku serve --check` report the cache's location and size? (ask @MichinaoShimizu)

## Sources

- [PR #591](https://github.com/MichinaoShimizu/kiroku/pull/591)

## Related logs

- DL-7
