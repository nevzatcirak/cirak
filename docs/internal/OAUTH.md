# OAuth: notes for developers

The user's guide is [docs/deploy/OAUTH.md](../deploy/OAUTH.md). What it leaves out for its reader is here.

- The design: ADR-039 (S5 is the change-over the guide walks through; section 2 fixes the one redirect the hosted claude.ai apps use). `bearer` is the static token of ADR-019.
- The live check against claude.ai (S6), written and not run by its author: [docs/runbooks/ADR-039-S6-live-check.md](../runbooks/ADR-039-S6-live-check.md). Until it has run, what claude.ai does when a refresh fails, and the token lifetimes it applies, are UNVERIFIED.
- A console page for the grants: ADR-039-A1 places the Connections page with the console approval (DQ-A1-1, the maintainer's); not decided and not built.
