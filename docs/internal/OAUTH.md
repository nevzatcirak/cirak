# OAuth: notes for developers

The user's guide is [docs/deploy/OAUTH.md](../deploy/OAUTH.md). What it leaves out for its reader is here.

- The design: ADR-039 (S5 is the change-over the guide walks through; section 2 fixes the one redirect the hosted claude.ai apps use). `bearer` is the static token of ADR-019.
- The live check against claude.ai (S6), written and not run by its author: [docs/runbooks/ADR-039-S6-live-check.md](../runbooks/ADR-039-S6-live-check.md). Until it has run, what claude.ai does when a refresh fails, and the token lifetimes it applies, are UNVERIFIED.
- The user guide's step 1 asks for a week of refreshes seen in `both` before the switch to `oauth`: that is the ADR's demand, said there without the ADR. The guide's words "has not been tried against claude.ai from start to end yet" stand for the S6 live check above, which the maintainer runs.
- A console page for the grants: ADR-039-A1 places the Connections page with the console approval (DQ-A1-1, the maintainer's); not decided and not built.
