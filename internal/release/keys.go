package release

// TrustedKeys are the base64 Ed25519 public keys whose signatures this build
// accepts. The private key lives only in the STRATUS_SIGNING_KEY secret of the
// GitHub repository (ADR-0013). Rotation: add the new key here and set
// Manifest.NextKey in the release that introduces it.
var TrustedKeys = []string{
	"PqQeuPcjc6qVuiuE1kSn8U+nF1SnMniyHsRJZ7dqp88=", // 2026-12-12, first release key
}
