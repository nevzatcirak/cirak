# Publishing: notes for developers

The user's guide is [docs/deploy/PUBLISHING_RUNBOOK.md](../deploy/PUBLISHING_RUNBOOK.md). What it leaves out for its reader is here.

- The design: [ADR-022 A3](../adr/ADR-022-A3-publishing-an-agents-branch.md) (PROPOSED), released in rc.25. Cirak never merges: D150. What the token can do, and the rulesets that narrow it: D158. Branch names `<type>/cirak-<workspace>[-<agent>]`, the seven ruleset patterns and the old `cirak/<workspace>/<agent>` branches: D168, ADR-022 A3 section 18.
- The keys (`publish.*`) and the words of every refusal (`publish_*`) are in [docs/CONTRACTS.md](../CONTRACTS.md).
- `publish_protected` is declared and never produced.
- `cirak config check` runs the start's own rules for publishing (CHECK-25).
