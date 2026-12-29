// Package node is the page of a Cirak that runs in the node form (ADR-042 A2 sections 1 and 5; slices N0, N1 and N2): the role and the keys it refuses, the loopback page with its
// Host, Origin and CSRF rules, and the setup code, the password, the lockout and the sessions. It starts nothing itself and reads no environment: the caller injects the
// directory, the clock and the audit line, so every rule is testable with fakes. The machine's own side (the dial, N3 and N4) is not here.
package node
