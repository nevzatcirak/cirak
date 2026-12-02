# @nevzatcirak/cirak

Cirak is a local MCP bridge for coding-agent sessions (<https://github.com/nevzatcirak/cirak>). This package is a
**launcher**: the Go binary comes from one of four platform packages that npm installs through
`optionalDependencies` (`@nevzatcirak/cirak-linux-x64`, `-linux-arm64`, `-darwin-x64`, `-darwin-arm64`).

```sh
npx @nevzatcirak/cirak version
npm install --global @nevzatcirak/cirak     # then: cirak version
```

- No install script runs, and nothing is downloaded at install or at run time beyond what npm itself fetches.
- The launcher checks the sha256 of the binary against the digest pinned in this package (taken from the signed
  `checksums.txt` of the release) before it runs it, then passes the arguments, the stdio, the exit code and the
  signals through unchanged.
- With `--omit=optional` (or `--no-optional`) no binary is installed; the launcher then prints the exact
  `install.sh` command of this version instead of downloading anything.
- The packages are published with npm provenance from the project's release workflow.

Supported: linux/x64, linux/arm64 (the macOS builds are experimental). There is no Windows build.
License: Apache-2.0.
