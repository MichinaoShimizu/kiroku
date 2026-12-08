# Feature proposals

Each run of `/feature-plan` (`.claude/skills/feature-plan/SKILL.md`) adds a section at the top. It proposes features and changes for kiroku from upstream changes (new versions, official docs and prices of the agents kiroku reads) and gaps in the current behavior, along three lines: the experience of the engineers who use kiroku (dx), the cost of using agents (cost) and how well people understand agent work (literacy). Proposals are material for the maintainer, not decisions: work starts only from a `[request]` issue the maintainer opens (`/request`). Recording what was declined and why keeps the next run from proposing it again. Only dummy data is used; never write real history, paths or user names here.

Template for a new section:

```markdown
## YYYY-MM-DD — <all | upstream | spec | dx | cost | literacy | quick> at <commit> (<version>)

### Upstream versions seen
| Agent | Version | Changes that matter to users |
|---|---|---|

### Proposals
| ID | Title | Axes | Score | Size | Status |
|---|---|---|---|---|---|
| P-YYYYMM-1 | | cost, literacy | | S | proposed |

Status: proposed · adopted #<issue> · declined <reason> · deferred <until / waiting for>

### Updates to earlier proposals
- P-YYYYMM-n: <new status> (<issue, PR or the maintainer's answer>)

### Not proposed
- <idea> — <reason: which precondition, already exists, declined earlier (ID or decision log)>

### Passed on
- <mismatch for /source-audit, /price-update or /quality-audit>
```

## 2026-12-08 — all at 94b59e9 (v5.3.0)

All sources and all axes. Baseline: the 2026-12-02 run (Claude Code 2.1.334, Codex 0.173.0 / codex-rs 76d282a, Kiro IDE 1.6.8, CLI 3.8.0, Crew ae74380e). IDs continue from P-202612-4.

### Upstream versions seen
| Agent | Version | Changes that matter to users |
|---|---|---|
| Claude Code | 2.1.335–2.1.339 (CHANGELOG b4b6968; 2.1.338 not listed) | Haiku 5.5 on Bedrock, Vertex and Foundry; the first message after a pause or resume was sometimes sent and counted twice before 2.1.339; `/btw` after a break no longer re-sends the whole conversation (`promptCacheTtl`); the status line's context percentages count against the auto-compact window (2.1.336); a line when auto-compaction gives up (2.1.336, transcript shape unknown); `Interrupt` hook event; skills can run in the background; several fixes for transcripts losing messages. Prices unchanged; Sonnet 5 stays at $2/$10; Opus 4.1 / 4 and Sonnet 4.5 / 4 marked retired |
| Codex | 0.174.0 (released); codex-rs 76d282a..0471024 (0.175.0 alphas only) | Released: per-subagent service tier (`spawn_service_tier_override`), `/status` with live limits. Unreleased: guardian (auto-review) usage written as `raw_response_completed` with a `guardian` object (#65312); spend caps with `unit`; new plan IDs; `client_turn_id` on turn events; goal tools under `goals.*`; `spawn_environment_ids`. Bundled models.json and prices unchanged |
| Kiro IDE / CLI | IDE 1.6.32, 1.6.42; CLI 3.8.1, 3.8.2 | Amazon Ergo (1M, 1.2x) in preview; CLI 3.8.1 makes `kiro-cli acp` V3 sessions use the saved compaction settings (affects Crew-run sessions). IDE releases are trust and MCP fixes only |
| Kiro Crew | 0.14.2 (2026-12-04), 0.14.3 (2026-12-06); 0.15.0 in CHANGELOG (unreleased); HEAD 7b02eb18 | Deleting a chat now deletes its archived history (0.14.2); Ergo in the model registry (0.14.3); 0.15.0: usage-limit failover to the next backend (still writes `usage_limit` with `reset_at`), idle compaction of dashboard chats (off by default; trigger not in the crew log), UI-only spend views |

### Proposals
| ID | Title | Axes | Score | Size | Status |
|---|---|---|---|---|---|
| P-202612-5 | Session review prompt: reset time and compaction kind in the timeline | literacy, cost | 2.0 | S | proposed |
| P-202612-6 | Tokens by type: show the 1-hour share of Claude Code cache writes | cost, literacy | 2.0 | S | proposed |
| P-202611-3 | Usage limit hits in the day report (carried; notes added) | cost, literacy | 2.0 | S | proposed |

Status: proposed · adopted #<issue> · declined <reason> · deferred <until / waiting for>

Notes:
- P-202612-5: `reviewEvents` (internal/web/js/session.js:306-307) writes bare "Hit a usage limit" and "Conversation compacted", while the view's `flowEvents` (session.js:217, 219) adds `limitReset` and `compactKind` (review.js:7-13). Add both to the prompt. The reset value differs by agent: Codex and Crew give a time (shown in the prompt's stated offset; Crew's is its own reading of the error text, docs/sources.md:273), Claude Code gives the error text as written (it may have no date or its own zone name), so write it as "resets (as written in the error): …" there, not as a time in the stated offset. Compaction kind is Claude Code only (Codex None, Kiro no marker); leave it out when `compactKind` is "", never default to "manual". Say "automatic", not "the context filled up": the `trigger` of idle compactions (2.1.290+) is not confirmed in testdata. Goes through `/report-eval`. Checked in code by this run.
- P-202612-6: `WeekUsage.CW` is `tot.CW + tot.CW1h` (internal/report/week.go:678) and `insTokens` shows one "Cache write" row (internal/web/js/insight.js:881). Claude Code records the 5-minute / 1-hour split (docs/sources.md:36); 1-hour writes cost 2x the input price against 1.25x, and `promptCacheTtl` / `subagentPromptCacheTtl` are the official settings that choose it. Smallest form: keep the one "Cache write" row and add "of which 1-hour (Claude Code): N (x%)" under it when 1-hour writes are above 0. Don't label the rest "5-minute": Codex writes are priced at the 30-minute rate (codex.go:190) and Crew's TTL is unknown (crew.go:1694). Older Claude Code lines without the breakdown count all writes as 5-minute (internal/core/usage.go:496-501), so say "at least". No good or bad: a 1-hour TTL can save reads after gaps. Subscription users are not billed by token; the text says "at API rates", like the rest of the view.
- P-202611-3 (new notes): still absent (`reportDayNumbers`, panels.js:153 onward). `limitHits` (review.js:3) counts per session, so one account limit stopping two sessions counts 2 and a subagent's hit counts for its parent: label it "usage limit hits (per session)" or merge hits within a minute. Name the agents that record hits (Claude Code, Codex, Kiro Crew; `core.Records`, internal/core/records.go:20-27) so the previous-day column doesn't read 0 for Kiro IDE / CLI. A hit can come from use kiroku can't see (browser, desktop app; docs/guide.md:325): the prompt must not tie it to that day's sessions.

### Updates to earlier proposals
- P-202612-3: adopted (PR #601, via `/source-audit` for #593; no `[request]` issue)
- P-202612-4: adopted with option (c) (PR #603; the maintainer chose (c))
- P-202611-3, -4, -5, -6 to -9, P-202612-1, -2: no issue yet; still proposed

### Not proposed
- Codex 5-hour / weekly window use on screen — shown before and removed in v3.0.0 with the other agent-specific metrics ("their definitions differ by agent", CHANGELOG.md:616; internal/core/native.go:3); `used_percent` is account-wide and the peak is about 100% exactly when a hit happens. No new evidence (precondition 6)
- Claude Code spend-limit `used_usd` / `limit_usd` — status line only, not in history (precondition 3)
- Kiro Ergo credit multiplier, Kiro trial credits — multipliers and plans are Not carried; Kiro records credits itself
- Crew 0.15.0 idle compactions as their own count — the crew log's `compaction/applied` carries no trigger and is Not read (precondition 3)
- Crew 0.15.0 Bot Usage, Sub-agents spend, Spend by folder — Crew UI views built from the usage rows kiroku already reads; nothing new in history
- Codex new plan IDs, spend cap `unit`, `client_turn_id`, goal tool namespace — Not read, and nothing a user would act on from them alone
- A Worth a look rule for compactions — no threshold that holds across agents; would put good or bad on a count (the Worth a look policy)

### Passed on
- `/source-audit` (Kiro Crew): 0.14.2 deletes a chat's archived history when the chat is deleted (kirocrew CHANGELOG.md:576); add it to docs/sources.md "History retention" and docs/guide.md:512, next to `kiroku serve --archive`. Crew's model registry has rows for Ergo but none for Fable 5.2, Opus 5, Sonnet 5 or GPT/Grok on the kiro-cli provider; check what `context_window` holds for those rows. docs/sources.md:90 ("carry only the key") is stale next to :91 (`acp_session_id`)
- `/source-audit` (Codex, when 0.175.0 is released): guardian usage in `raw_response_completed.guardian` (#65312) names the review model, which can be a priced model when overridden (codex.go:1069 skips it as unpriced); `incomplete_error` records are kept out of thread totals and must not be counted twice. `spawn_service_tier_override.inherited_service_tier` vs the child's own `service_tier`
- `/source-audit` (Claude Code): whether the 2.1.336 "auto-compaction gave up" line and the `Interrupt` hook reach the transcript; which `compactMetadata.trigger` idle compactions write; first messages sent twice before 2.1.339 (counted twice in usage, per the CHANGELOG) — whether kiroku should note it for those versions; Kiro Ergo model ID and 1M window in internal/core/context.go
- `/quality-audit` (prompts): the session review Numbers table (session.js:326) and the day report (panels.js:129-130) print 0 compactions / limit hits for agents that record neither (Kiro IDE / CLI V3 and V2 for both, Kiro Crew for compactions; `core.Records`); they should say "not recorded" (precondition 3)
- Issue #593 is still open: docs/upstream/agents.md is behind (Claude Code 2.1.339, Codex 0.174.0, Kiro CLI 3.8.2, Kiro IDE 1.6.42, Kiro Crew 0.14.3)

## 2026-12-02 — upstream at cd62b36 (v5.3.0)

Upstream only. The 2026-11-27 run (PR #584) is the section below; the 2026-11-29 run (PR #592) was closed without merging. Their versions are the baseline here, and their IDs (up to P-202612-2) are not reused.

### Upstream versions seen
| Agent | Version | Changes that matter to users |
|---|---|---|
| Claude Code | 2.1.333 (2026-11-30), 2.1.334 (2026-12-01) | Auto-compact on current 1M models defaults to about 400K (`auto`, rolling out; model-config "Compaction near 400K on a 1M model"); `/autocompact` and a `/config` row set the window; `modelPricing` keys `cacheWrite5m`, `cacheWrite1h`, `longPrompt`; files are no longer re-attached after compaction; gateway spend-limit 429 carries `error_code: spend_limit_reached`; prompt-cache fixes (skills list resent on resume). No new models; prices unchanged |
| Codex | 0.173.0 (stable, 2026-12-02); codex-rs 8b2a4a4..76d282a | `token_usage_record` gets an optional `model` per sampling request (protocol.rs:2629-2631); spend caps carry `unit` (`credit` / `usd`); MultiAgent V3 with a `stop_agent` tool; `codex cloud` / `codex apply` removed. GPT-5.6 Sol promotional price has ended (higher rates on the official page) |
| Kiro IDE / CLI | IDE 1.6.2, 1.6.8; CLI 3.7.0, 3.7.1, 3.8.0 | Models Amazon Ergo (1.2x), GPT 6 Luna (0.2x / 0.4x over 272K), GPT 6.2 Astra (7.2x / 14.4x); CLI compacts before a request that would be too large; Kiro reviewer (`/review`, uses credits, storage undocumented); memory sync |
| Kiro Crew | 0.14.0 announced; tags v0.15.0-rc.1/rc.2, v0.14.1-rc.1/rc.2; HEAD ae74380e | Usage-limit rows carry `meta.reset_at` (already in v0.14.0); subagents stopped at a limit write a usage row; Kiro's overage refusal now counts as `usage_limit`; `subagentCompletion.credits`; app guest entries in the crew log |

### Proposals
| ID | Title | Axes | Score | Size | Status |
|---|---|---|---|---|---|
| P-202612-3 | Reset time on Kiro Crew usage limit hits | dx, cost | 2.0 | S | proposed |
| P-202612-4 | "Long conversations" no longer catches Claude Code sessions on 1M models that compact near 400K | cost, literacy | 2.0 | S | proposed (needs a decision on the threshold) |

Status: proposed · adopted #<issue> · declined <reason> · deferred <until / waiting for>

Notes:
- P-202612-3: Crew writes `meta.reset_at` (ISO UTC) on `usage_limit` rows when the error carried a reset clause (`dashboard/chat_turn/recovery.py:341`, `:377-389`, in tag v0.14.0). kiroku keeps only `meta.kind` (internal/source/crew.go:1083-1094) and calls `s.Limit(r.t, "")` (crew.go:1455-1458); `core.Builder.LimitUntil` (internal/core/session.go:405) already serves Codex (P-202611-2). The value is Crew's reading of the error text (`limit_reset.py`, host time zone, capped at 8 days ahead), not a value from the service; the docs say so. Older rows and errors without a reset clause keep no reset time. Fix docs/sources.md:99 and the Usage limits row ("Crew gives no reset time"), docs/guide.md:325, i18n.js:299 and summary.js:35. Test with fractional seconds and `+00:00`. Checked in source by this run.
- P-202612-4: `longCtxOf` needs a peak of at least half the model's window (`ctxPeakMin`, internal/web/js/review.js:22), 500K on 1M models. Claude Code 2.1.334 compacts those models near 400K by default (CHANGELOG.md:134; model-config "Compaction near 400K on a 1M model"), so their peaks stay under 500K and the rule stops flagging them, while docs/guide.md:326 (Compactions) still points to "Long conversations". The window is not in history (the setting, rolling out, and `compactMetadata.preTokens` is Not read, docs/sources.md:267), so kiroku can't tell 400K from 1M per session. Options for the maintainer: (a) cap the peak bar for Claude Code at a fixed value below 400K (e.g. 200K) when the window is 1M; (b) keep the rule and say in the Compactions and Long conversations text that from Claude Code 2.1.334 sessions on 1M models may compact near 400K and so may not be flagged; (c) both. Recommend (c). Wording says "may", never that the version caused more compactions.

### Updates to earlier proposals
- P-202611-1: adopted #569 (PR #579); P-202611-2: adopted #570 (PR #580)
- P-202611-3, -4, -5, -6 to -9, P-202612-1, -2: no issue yet; still proposed (P-202611-6 to -9 in the 2026-11-27 section below; P-202612-1, -2 only in the closed PR #592)
- P-202611-4 (Codex effort): no change to `turn_context.effort` since the baseline

### Not proposed
- Per-response model for Codex `token_usage_record` — a reading fix, not a feature (passed on)
- Kiro credit multipliers for Ergo, Luna, Astra — multipliers are Not carried; Kiro records credits itself
- Kiro reviewer runs and their credits — where they are stored is undocumented (precondition 3)
- Crew `subagentCompletion.credits` — credits already come from usage rows; counting both would double count
- Claude Code `modelPricing` cache-write keys — kiroku uses `cost-state` as recorded; no new number to show

### Passed on
- `/price-update`: GPT-5.6 Sol promotional price ended; internal/core/usage.go:71, 104 (and the Flex / Fast rows) and docs/upstream/openai-pricing.md still hold the promotional rates; `PricesAsOf` is "2026-11"
- `/source-audit`: Codex `token_usage_record.model` (b26c32c8) — price each record by its own model when present (codex.go:680-694 uses `cf.model`); Codex spend cap `unit` (`credit` / `usd`); Codex MultiAgent V3 `stop_agent` and how subagents are counted; Claude Code gateway 429 `spend_limit_reached` as a limit hit; Kiro model IDs and context windows for Ergo, GPT 6 Luna, GPT 6.2 Astra (internal/core/context.go); Kiro CLI 3.7 automatic compaction marker in V3 history; Crew overage refusal as `usage_limit`, and crew log `app:<name>` entries
- `/quality-audit` (docs): docs/upstream/agents.md lists Kiro CLI 3.6, Kiro IDE 1.5 and Kiro Crew 0.13.1 (issue #593 open)

## 2026-11-27 — literacy (theme: is the harness working?) at 9bf371b (v5.3.0)

Theme from the maintainer: help people see whether their harness (CLAUDE.md / AGENTS.md, skills, hooks, subagents, CI) works, from history: sessions that finish, fewer interventions, cost per outcome, rework, before and after a harness change. There is no single "harness level" to measure; the proposals show the signals next to each other without scoring them. Most measures already exist: "Claude Code sessions that reached a commit or PR", "Prompts with corrections or interruptions", "Possible friction", cost per AI commit, "AI commits changed again within 3 days", subagents, and 13-period trends with the usual range. What is missing is a way to see when the harness changed, and which skills run.

### Upstream versions seen
| Agent | Version | Changes that matter to users |
|---|---|---|
| Claude Code | 2.1.332 (docs/upstream/agents.md) | Skills, hooks and subagents are documented. Hook-injected text is saved in the transcript. `permission-mode` / `mode` lines exist but their values are not documented |
| Codex | 0.172.0 | `turn_context` keeps `collaboration_mode` and `approval_policy`. Hook and approval events are not persisted (rollout policy.rs) |
| Kiro IDE / CLI | IDE 1.5, CLI 3.6 | Steering, hooks and specs docs say nothing about what is written to history |
| Kiro Crew | 0.13.1 | No change relevant to the theme |

### Proposals
| ID | Title | Axes | Score | Size | Status |
|---|---|---|---|---|---|
| P-202611-6 | Mark commits that changed agent instruction or skill files, per project | literacy, dx | 1.5 | M | proposed |
| P-202611-7 | Skill runs by name in the session view and day report (Claude Code) | literacy, dx | 1.5 | S | proposed (needs a `/source-audit` row first) |
| P-202611-8 | Tool calls that returned an error, per session | literacy | 0.25 | M | proposed (candidate) |
| P-202611-9 | Codex collaboration mode (plan / default) per session | literacy | 0.25 | M | proposed (candidate; goes with P-202611-4) |

Notes:
- P-202611-6: commits already carry file paths (`META.git`, `c.files`; internal/web/js/review.js:77). Decide in Go, before the 40-file cap (internal/gitlog/gitlog.go:75, 565), whether a commit touches `CLAUDE.md`, `AGENTS.md`, `.claude/**`, `.codex/**` or `.kiro/steering/**` at any depth, and send a flag. Handle rename paths (`dir/{a => b}`). Show it per project (e.g. in "What changed from the last period" or the project's row), not on the all-repo trends, and show no before/after difference: a marker is a date, not a cause. Name it "commits that changed agent instructions or skills": only the user's own non-merge commits are read (gitlog.go:522-526), and user-level files (`~/.claude/CLAUDE.md`, `~/.claude/skills`, `settings.json` hooks, `~/.codex/AGENTS.md`), `CLAUDE.local.md` and uncommitted edits are not in git. Paths are already escaped (internal/web/js/git.js:37). Needs a decision: decision log 0003 asks whether commits may show inside a private Crew conversation's time span. All agents (git).
- P-202611-7: `core.Builder.Tool` counts tools by name only (internal/core/session.go:450), so every skill is "Skill". Keep only the skill name, never its `args` (they can hold prompt text), and escape it (`plugin:skill`). Skills typed as slash commands are already prompts of kind `command` (internal/core/kind.go:57-65); show both or say "run by the model". Settle where a skill run inside a subagent counts. The `Skill` input field is not in testdata, and older versions used another tool (`SlashCommand`), so `/source-audit` adds the row and testdata first; older versions are "?". Codex and Kiro have skills too: "?" until checked, not "not recorded". Needs a decision: whether skill names show for private sessions, where tool names are kept (docs/sources.md:123). Certainty ×0.5 (shape not confirmed on disk).
- P-202611-8: Claude Code `is_error` also covers permission denials, hook blocks and interruptions; non-zero exits include `grep` with no match and expected failing tests; `core.ResultFailed` treats Codex "Process running" as a failure (internal/core/output.go:329). Word it "returned an error", never rework or quality. Needs a `core.Records` key (internal/core/records.go:20-27) so agents without results show "not recorded".
- P-202611-9: read only the mode value from `turn_context.collaboration_mode` (internal/source/codex.go:558-564 reads model and cwd), never its developer instructions; unknown values are "other" and a missing value is "not recorded", not "default". Claude Code's `mode` lines are not read (claude.go:940), so say it is Codex only. Do it together with P-202611-4 (effort, same `turn_context`).

### Updates to earlier proposals
- None checked in this run (theme run). P-202611-3, 4 and 5 are still proposed as far as this file shows.

### Not proposed
- A single "harness level" score — puts good or bad on numbers (the Worth a look policy) and mixes measures that differ by agent.
- Hook pass / block / fail — Codex does not persist hook events (rollout policy.rs); Claude Code keeps hook text but not a status kiroku can rely on (precondition 3).
- Permission prompts and denials — Codex approvals are not persisted; Claude Code's shape is unknown (precondition 3).
- Whether CLAUDE.md / AGENTS.md exists in a repo — a static check of files, not history; it shows that a file exists, not that it works.
- Test or CI runs guessed from shell commands — guessing from command text, different per agent and project.
- A commit/PR outcome share for Codex and Kiro — v5.3.0 keeps "sessions that reached a commit or PR" for Claude Code only on purpose.
- Comparing two chosen date ranges — overlaps the period comparison and usual range; P-202611-6 gives the dates to read the existing trends against.

### Passed on
- `/source-audit`: add rows for skills (Claude Code `Skill` tool input, older `SlashCommand`; Codex and Kiro skills), Claude Code `permission-mode` / `mode` values, Codex `collaboration_mode` and `approval_policy`, and what "saved in the transcript" means for Claude Code hook output (2.1.277 stop hook summary, 2.1.193 auto-mode denial reasons, 2.1.292 instruction-file line).

## 2026-11-24 — all at 1a5487b (v5.1.1)

First run; no earlier proposals to update.

### Upstream versions seen
| Agent | Version | Changes that matter to users |
|---|---|---|
| Claude Code | 2.1.251–2.1.331 (CHANGELOG) | Opus 5.5, Sonnet 5.5, Haiku 5.5 and Fable 5.2 (all 1M context; prices already in the table); idle compaction of 200K+ conversations before the 1-hour cache expires (2.1.299, `idleCompaction`); effort for subagents (`CLAUDE_CODE_SUBAGENT_EFFORT`, Agent `effort`); `/cost` and status line show prompt-cache hits and likely miss causes (2.1.251, 2.1.260); "5-hour limit" wording (2.1.312); fast mode for Opus 4.8 removed on 2026-11-30 (2.1.316); transcripts record each request's system prompt, tools and parameters (2.1.300) |
| Codex | codex-rs HEAD 1f43c02 (2026-11-24); release notes not reachable | `turn_context.effort` (reasoning effort per turn), `collaboration_mode` (plan/default), thread goals with `token_budget` and `turn_aborted.reason = budget_limited`, `rate_limits.*.resets_at`, credits balance, `individual_limit`, `spend_control_reached`; model reroutes are no longer persisted |
| Kiro IDE / CLI | IDE 1.5.11, CLI 3.5.0 | Claude Fable 5.2 Preview (Enterprise, 1M, 6x credits); per-model credit multipliers with long-context surcharges; model fallback settings; CLI V3 auto-compaction threshold (default 80%) |
| Kiro Crew | 0.14.0 | Kiro Agent runs on Crew's own engine (KAS) by default; `kirocrew usage` (credits by day, model, agent, session); crew log `compaction/applied`, `context/measured`, `model/selected`, `background/completed` |

### Proposals
| ID | Title | Axes | Score | Size | Status |
|---|---|---|---|---|---|
| P-202611-1 | "Expensive models for light work" also counts Fable (not only Opus) | cost, literacy | 3.0 | S | adopted #569 |
| P-202611-2 | Reset time on Codex usage limit hits | dx, cost | 2.0 | S | adopted #570 |
| P-202611-3 | Usage limit hits in the day report | cost, literacy | 2.0 | S | proposed |
| P-202611-4 | Codex reasoning effort per turn in the session view | cost, literacy | 1.5 | M | proposed (needs a `/source-audit` row first) |
| P-202611-5 | Kiro Crew compactions from the crew log (kiro-cli backend only) | cost, literacy | 0.5 | M | proposed (candidate) |

Status: proposed · adopted #<issue> · declined <reason> · deferred <until / waiting for>

Notes:
- P-202611-1: the price table puts Fable 5.2 at $8/$40, twice Opus 5.5 ($4/$20), but `lightOf` (internal/web/js/review.js:21-22) and the day report (internal/web/js/panels.js:136) match `/opus/i` only. A price-based bar was considered and left for later: "Opus-class" has no fixed price (Opus 4.1 $15, Opus 4.x $5, Opus 5.5 $4), Codex service tiers change what was paid, `--prices` overrides need the Go side to send a per-model flag, and the bar would move with every `/price-update`. The wording "Opus-class" (summary.js:54, i18n.js:605, 665) changes with it. Kiro Opus sessions (credits, no USD) stay in the day report signal and stay out of Worth a look, as now.
- P-202611-2: `RateLimitWindow.resets_at` (codex-rs/protocol/src/protocol.rs:2788) is not read (docs/sources.md "Usage limits"). Take it from the snapshot that recorded the hit, from the window at or over 100%; credits-depleted hits have no reset time. Claude Code already shows "(resets 21:00)".
- P-202611-3: the day report (panels.js:101-142) has no limit hits; they have timestamps, so they can be counted for the day. Corrections and interruptions are per session and need their timestamps (`InterruptsAt`, `Fix`) to be counted per day; cache share is not in the daily aggregate. Both are left for later. A change to `reportPrompt` goes through `/report-eval`.
- P-202611-4: `TurnContextItem.effort` (protocol.rs:3792) is in every `turn_context`; codex.go:548-555 reads only the model and cwd. docs/sources.md has no effort row, so `/source-audit` adds it first (precondition 3). Effort can change per turn; a missing value means the model's default, and `none` is a real level. Kiro Crew carries it as a model suffix (`gpt-6-astra[max]`); Claude Code is unconfirmed. Show the value without good or bad.
- P-202611-5: `compaction/applied` is written by default (kirocrew crew_log/emit_turn.py), but `KIROCREW_CREW_LOG` can turn the log off, so no log is not 0. Codex- and Claude Code-backed conversations already count compactions in their own history; count only kiro-cli-backed rows. Checked by the reviewer, not by this run (certainty ×0.5).

### Not proposed
- Worth a look for cache written again after an idle gap — the write after a gap mixes the expired prefix with new content, every session's first response writes the cache, Claude Code's idle compaction writes near the 1-hour TTL, and Codex records no TTL; a finding would claim a cause the history can't show (precondition 3). At most a Claude Code-only upper bound later.
- Claude Code compaction trigger and size before compaction — the trigger is already shown in the prompt flow (session.js:149); `preTokens` is close to the input of the response before it, which is already read (peak context).
- Anything that runs an agent (precondition 2; decision logs 0010, 0011), a monthly AI report (0012), the weekly report prompt (removed), the year chart (removed, #454), Journey/Project views (0014).

### Passed on
- `/price-update`: GPT-5.6 Sol promotional price ends 2026-11-30; fast mode for Opus 4.8 is removed on 2026-11-30 (Claude Code 2.1.316).
- `/source-audit`: add rows for reasoning effort (Codex `turn_context.effort`, Kiro Crew model suffix, Claude Code unconfirmed); Codex `model_reroute` is no longer persisted, so the reader's entry matches only older files; Claude Code 2.1.300 writes each request's system prompt, tools and parameters into the transcript (shape unknown; check that nothing of it is shown or copied); where Kiro Crew's KAS engine stores conversations; Kiro V3 compaction and fallback-model records (docs are silent).
- `/source-audit`: Codex release notes could not be read in this run; check the versions behind the fields above.
