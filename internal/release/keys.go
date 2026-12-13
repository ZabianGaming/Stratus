package release

// TrustedKeys are the base64 Ed25519 public keys whose signatures this build
// accepts. The private key lives only in the STRATUS_SIGNING_KEY secret of the
// GitHub repository (ADR-0013).
//
// The backup key's private half is kept offline by the owner (password
// manager), never on GitHub or this PC. It is used only if the primary key is
// lost or exposed: put it in STRATUS_SIGNING_KEY, release, and in that release
// replace the lost key here with a new one. Without a backup, losing the
// primary key would strand every installed copy.
//
// Rotation: a release signed with a key that the installed copies trust adds
// the new key here; the release after it may be signed with the new key.
var TrustedKeys = []string{
	"PqQeuPcjc6qVuiuE1kSn8U+nF1SnMniyHsRJZ7dqp88=", // 2026-12-12, primary (GitHub secret STRATUS_SIGNING_KEY)
	"Bhz2tpMnCwLtQ4yFennopKuYoO+MAngFmK0JSAsBnzI=", // 2026-12-12, offline backup (owner's password manager)
}
