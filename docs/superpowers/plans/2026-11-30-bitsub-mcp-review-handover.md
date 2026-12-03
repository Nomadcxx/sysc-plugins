# bitsub handover — after the spec-gap fixes, before the MCP surface review

Date: 2026-11-30 · Machine: archPC (the laptop testbench is offline; it must not block development)

This hands over from the session that executed `2026-11-29-bitsub-handover.md`,
`2026-11-29-notify-actions-and-text-spans.md`, bitsub Tasks 14–15, an independent review, and the fixes that review
produced. **The next task is §5: review the MCP surface.** Read §1–§4 for state first.

## 1. State: everything is merged and running on archPC

| Piece | Revision | Notes |
|---|---|---|
| sysc-notify | tag `v0.2.0` (a99fde4), PR #80 | Producer actions + `producer-actions` hello capability. The stray local `v0.2` tag in `~/sysc-notify` was never pushed; harmless. |
| sysc-shell | main `c47a6130` (PRs #651 minor 29, #652 minor 30) | Deployed via `scripts/deploy`, `vcs.modified=false`. Runs under `sysc-shell.service` again (it had been running outside the unit since a start-limit-hit on 25 Nov). |
| sysc-plugins | main `ae33ecd` (PRs #345 Task 14, #346 spec gaps + review fixes) | bitsubd and the plugin both built from it. |
| bitsubd | `ae33ecd`, schema version 2 (migration `0002_email_pending.sql`) | Loopback only: `tailscaled` isn't running on archPC. `gog_bin` is absolute in `~/.config/bitsub/bitsubd.json`. |
| plugin | `~/.config/sysc-shell/plugins/org.sysc.bitsub` → `~/.local/share/sysc-plugins/builds/bitsub-ae33ecd/org.sysc.bitsub` | Enabled, bar slot after moonbit. |

Rollbacks: `~/.local/bin/sysc-notify.before-v020-20261130-014714`, `~/.local/bin/sysc-shell.before-deploy-20261130T023839`,
`~/.local/bin/bitsubd.before-0002`, DB `~/.local/share/bitsub/backups/bitsub-before-0002-20261130-030810.db`,
`~/.config/sysc-shell/config.json.before-bitsub-20261130-015938`.

Tokens (`bitsubd token list`): `archpc-plugin` (in `~/.config/bitsub/client.json`), `laptop-plugin`
(`~/.config/bitsub/.laptop-plugin.token`, for the laptop later), `claude-archpc` (Claude Code, user scope),
`codex-archpc`, `opencode-archpc` (both in `~/.config/bitsub/mcp.env`, mode 0600, sourced from `~/.zshenv`).

MCP clients, all connected to `http://127.0.0.1:7733/mcp`:
- Claude Code: `claude mcp list` shows bitsub connected.
- Codex: `[mcp_servers.bitsub]`, `bearer_token_env_var = "BITSUB_TOKEN_CODEX"`.
- opencode 2.3: `mcp.servers.bitsub` with `"oauth": false` and `Authorization: Bearer {env:BITSUB_TOKEN_OPENCODE}`;
  `opencode mcp list` shows it connected. Two traps found:
  - opencode resolves MCP through a long-running `opencode serve --service`. That service must start from a
    shell that has the token, which `~/.zshenv` now guarantees for zsh. A service started any other way (a
    desktop launcher, say) gets a 401.
  - `opencode mcp add` cannot set `"oauth": false`. Without it opencode attempts OAuth and reports "needs
    authentication".
- The skill is installed in `~/.claude/skills/bitsub`, `~/.codex/skills/bitsub` and
  `~/.config/opencode/skills/bitsub`, all from `ae33ecd`.

## 2. Verified live on archPC

- An agent added a trial over MCP. A headless Claude Code run recorded it, with actor `claude-archpc`.
- The calendar mirror created the event in the "Subscriptions" calendar. The live gog JSON matches the fixtures
  (`id` and `extendedProperties.private` keys `bitsub`, `bitsub_hash` and `bitsub_id`).
- A panel Keep click and a toast Keep click both reached bitsubd (actor `archpc-plugin`), routed
  toast → shell → plugin → bitsubd.
- The critical reminder toast shows Keep/Cancel and stays until dismissed: sysc-notify keeps critical toasts that
  ask for the server default.
- The reminder email and the Monday digest arrived after the owner re-consented Gmail.
- Not seen live yet: a toast **body** click opening the panel.

## 3. Owner constraints for whoever continues

- **Do not add, edit or delete subscriptions.** That includes the two test entries "Test trial" and "Smoke check",
  both now kept. The owner will have open-weight or smaller models (Codex, opencode) enter the real list through
  the skill, to prove the skill works. A frontier model doing it proves nothing.
- The laptop is not a blocker. Its steps (plugin, `client.json` with the laptop token, Tailscale binding, MCP
  entries) wait until it's back.
- Deploys follow the memory rules: build from a worktree containing origin/main; `scripts/deploy` for the shell;
  a shell restart to pick up a plugin. The commit-msg hook bans words containing "bot", "agent", "claude",
  "codex" and "llm" (watch "both"). Fresh worktrees need the `BEADS_DB` scratch-copy workaround to commit. Go
  commands need `-p 2`, and `-race` runs one package at a time (the shell package needs `-timeout 40m`).
- The auto-mode permission check blocks editing `~/.zshenv` and other harnesses' configs. Hand the owner a
  script for those.

## 4. Open items besides §5

- Minor findings from the independent review, not fixed:
  - #7: the card-number rule only checks `payment_label` and only space/dash separators; `url` has no length cap.
  - #8: a charge locks today's FX rate, not the rate on its date; unrated charges are re-converted on every poll.
  - #9: for a cancel with notice, the calendar event sits on the cancel-by date, which can be past while the nag
    continues.
  - #10: a trial with cancel intent loses its 7-day step.
  - #11: `update_subscription` has no `allow_duplicate`, but the rename error tells the agent to pass it.
  - #12: `token revoke` only takes effect after a restart, and the CLI doesn't say so.
- The six deferred minors in `2026-11-29-bitsub-handover.md` §6.
- Toast body click → panel open: implemented and tested, not yet seen live.
- Laptop deployment (§3).

## 5. Next task: review the MCP surface. Do we want a tool-only server?

The owner noticed that bitsub's MCP server lists no resources or resource templates. Decide deliberately whether
tool-only is right, and change it if not. No code was written for this yet.

**What exists today**
- `plugins/bitsub/server/mcptools/tools.go`: `NewServer(svc, version, auth)` registers ten tools
  (`list_subscriptions`, `get_subscription`, `add_subscription`, `update_subscription`, `set_intent`,
  `confirm_cancelled`, `record_charge`, `upcoming`, `totals`, `delete_subscription`) and an `Instructions` string.
- No resources, resource templates or prompts are registered. No tool sets annotations (`readOnlyHint`,
  `destructiveHint`, `idempotentHint`, `openWorldHint`).
- It is served at `/mcp` (streamable HTTP) from `plugins/bitsub/server/httpapi/api.go:21`. The actor comes from
  each request's bearer token via `httpapi.Auth.Actor` (handover 2026-11-29 §5).
- SDK: `github.com/modelcontextprotocol/go-sdk v1.8.0`, which has `mcp/resource.go` and `mcp/prompt.go`.
- Spec §9 lists tools only and requires one service layer behind every front door, so behaviour and validation
  can't drift. Any new read path must go through `service`, not the store.

**Questions to answer, with evidence**
1. **Who would use resources?** In MCP, tools are model-controlled and resources are application-controlled: the
   user or harness attaches them, for example by `@`-mention. Check what each installed harness actually does
   with resources, from its help, docs or source, not from memory: Claude Code (`claude --version`), codex-cli
   0.172, opencode 2.3.2. A resource no harness surfaces is dead weight.
2. **Candidates if worthwhile**, all read-only and backed by the same service calls as the tools:
   - `bitsub://subscriptions` (the list)
   - a template `bitsub://subscriptions/{id}`
   - `bitsub://totals`
   - `bitsub://upcoming{?days}`
   Consider whether resource change notifications (subscribe/listChanged) are worth wiring to `svc.Changed()`.
3. **Prompts may matter more than resources for the owner's goal.** MCP prompts could ship the skill's workflows
   ("record a subscription from what I tell you", "what's renewing this week", "weekly review") as slash
   commands in harnesses that support prompts, with no skill file to install. Check support in each harness.
   Weigh the cost: two copies of the rules (SKILL.md and prompt text) can drift.
4. **Tool annotations are probably the cheapest win.**
   - `readOnlyHint` on `list_subscriptions`, `get_subscription`, `upcoming` and `totals`.
   - `destructiveHint` on `delete_subscription` and `confirm_cancelled`.
   - `idempotentHint` on `set_intent` (it is a no-op when the intent is unchanged).
   Harnesses use these for permission prompts, which helps a weaker model work unattended. Verify how each
   harness treats them.
5. **Structured output.** Check whether the typed `AddTool` handlers already emit `structuredContent` and
   `outputSchema` (go-sdk derives them from the output type), and whether the skill should point weaker models at
   specific fields (it already names `price_display`).

**Deliverable**
- A short decision record covering tool-only vs resources vs prompts, and annotations, with the harness evidence.
  Add it to the spec as an amendment, or as `docs/superpowers/specs/` notes.
- Then implement what is decided: TDD through the SDK's in-memory transport, like the existing `mcptools` tests.
- Then deploy bitsubd (build from main, `install`, `systemctl --user restart bitsubd`), refresh the three skill
  copies if SKILL.md changes, and confirm each harness with a read-only call.
- Stay off the subscription list (§3).

## 6. Where the records are

- Plan ledger with every ruling: `~/worktrees/sysc-plugins-bitsub/.superpowers/sdd/2026-11-29-notify-actions-and-text-spans/progress.md`.
- Spec, with an errata section added 2026-11-30: `docs/superpowers/specs/2026-11-29-bitsub-design.md`.
- Worktrees from this session, safe to remove once no longer needed:
  - `~/worktrees/sysc-notify-producer-actions`, `~/worktrees/sysc-notify-v020`
  - `~/worktrees/sysc-shell-notify-actions`, `~/worktrees/sysc-shell-text-spans`, `~/worktrees/sysc-shell-main-c47a6130`
  - `~/worktrees/sysc-plugins-bitsub-actions`, `~/worktrees/sysc-plugins-bitsub-gaps`, `~/worktrees/sysc-plugins-main-bitsub` (detached at main; the MCP setup script read the skill from here)
