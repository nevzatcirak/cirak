package console

// Task #1099 item 3: the attach extension (ADR-037) the installer puts into code-server. The values are copies of extension/cirak-attach (PINNED.json,
// package.json); TestTheInstallerPinEqualsThePinnedExtension keeps them equal. The hash is a variable only so a test can pin another artifact.
const (
	AttachExtensionID      = "cirak.cirak-attach"
	AttachExtensionVersion = "0.1.0"
)

// AttachExtensionSHA256 is the sha256 of the pinned cirak-attach .vsix (64 lower-case hex characters).
var AttachExtensionSHA256 = "151e2785e35146cbf1646dd1d92a458e917fecae82b7c8dfa9e6b98da378dd51"
