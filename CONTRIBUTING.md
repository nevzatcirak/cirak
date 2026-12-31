# Contributing to Cirak

Thank you for wanting to help. Cirak is maintained by one person, so answers can take a few days.

## Questions, bugs and ideas

Open an [issue](https://github.com/nevzatcirak/cirak/issues/new/choose) and pick **Bug** or **Idea**. A security problem goes privately, as [SECURITY.md](SECURITY.md) says, never in an issue.

Put never a token, a password or the contents of a private session in an issue: leave the value out and say where it was.

## A change

For anything larger than a small fix, please open an issue first, so that we agree on the way before you spend the time.

1. Fork the repository and make a branch from `main`.
2. Build and test with Go (the version in `go.mod`):

   ```sh
   go build ./cmd/cirak
   gofmt -l .        # prints nothing when the formatting is right
   go vet ./...
   go test ./...
   ```

3. Add a test that fails without your change and passes with it.
4. Open a pull request to `main` and say what it changes for a person who uses Cirak.

The checks run on every pull request; a pull request is merged only when they pass.

By sending a change you agree that it is published under the project's [Apache 2.0 license](LICENSE).

## Adding a page, a script or a POST to the console (ONE-LIST)

What the console serves is pinned in three places, each one entry to a line and sorted, and the tests read them instead of keeping lists of their own:

- **A script** (`internal/dashboard/assets/dashboard-x.js`): its file, and **one line** in `internal/dashboard/assets/scripts.tsv`: `file TAB cap TAB flags`. The cap is the bytes of its own (`0`: none, it is under the 16 KiB of one script); the flags are `w` (it may POST and nothing else that writes) and `s` (it is counted in the 40 KiB sum of the D94). A script without `w` that mentions POST fails; a script over its cap fails; a file in `assets/` that has no line, or a line with no file, fails; the gate's pinned routes and the record of ADR-038 A6 (`internal/workspace`) take the script from the same line. The page template names it with a constant (`scriptX` in `handler.go`).
- **A page** (a GET): its route in the dashboard's route table, and **one line** in `pinnedExact` (an exact route) or `pinnedPrefixes` (a prefix route) in `internal/console/pinned_routes_test.go`; the reviewer decides there that it is exposed. Its row in `internal/access/routes.go` is the access table's.
- **A POST template**: its line in `pinnedWrites` (same file), its row in `access.WriteRows` and its gate matcher; the count is the list's length, nothing else says "31".
