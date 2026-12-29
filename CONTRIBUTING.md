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
