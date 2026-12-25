# Latest versions of the agents kiroku reads

Written by `go run ./tools/upstream`; the weekly Upstream workflow opens an issue when this file changes.
A new version is a reason to check that kiroku still reads its history (`/source-audit`), not proof that anything broke.

| Agent | Latest | Source |
|---|---|---|
| Claude Code | 2.1.358 | npm @anthropic-ai/claude-code |
| Codex | 0.180.0 | npm @openai/codex |
| Kiro CLI | 3.13 | kiro.dev/changelog (CLI entries) |
| Kiro IDE | 1.7.76 | kiro.dev/changelog (IDE entries) |
| Kiro Crew | 0.17.0 | GitHub kirodotdev/kirocrew (latest release) |

## Tools pinned in the workflows

Dependabot does not track these. Pinned is read from `.github/workflows/ci.yml` and `release.yml` (Go from the `toolchain` line of `go.mod`); when Latest is newer, bump the pin there by hand (`tools/check.sh` reads staticcheck and govulncheck from `ci.yml`) and update Pinned here.

| Tool | Pinned | Latest | Source |
|---|---|---|---|
| staticcheck | 2026.2.2 | 2026.2.2 | GitHub dominikh/go-tools (latest release) |
| govulncheck | 1.11.0 | 1.11.0 | proxy.golang.org golang.org/x/vuln (@latest) |
| syft | 1.57.2 | 1.58.0 | GitHub anchore/syft (latest release) |
| GoReleaser | 2.20.6 | 2.20.6 | GitHub goreleaser/goreleaser (latest release) |
| Go | 1.27.5 | 1.27.5 | go.dev/dl (latest stable release) |
