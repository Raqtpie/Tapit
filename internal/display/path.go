// Package display filters optional, already-public observations. It never
// reads files, interprets commands or grants access to a project or file.
package display

import (
	"io/fs"
	"regexp"
	"strings"

	"tapit/protocol/textsafe"
)

// Keep the download policy independent of the stricter rules for automatic
// previews. Callers validate and normalize platform paths before this check.
var privateFile = regexp.MustCompile(`(?i)(?:^|/)(?:\.env(?:\.[^/]*)?|\.ssh|\.gnupg|\.aws|\.azure|\.kube|\.git|\.tapit|\.claude|\.netrc|\.npmrc|\.pypirc|\.docker|keychains|cookies|login data|auth\.json|credentials(?:\.[^/]*)?|id_(?:rsa|ed25519|ecdsa)|[^/]+\.(?:pem|p12|pfx|key|keychain-db))(?:/|$)`)

func PrivateFile(path string) bool {
	return privateFile.MatchString(path)
}

var (
	privateName = regexp.MustCompile(`(?i)(?:secret|password|passwd|credential|private[-_ ]?key|api[-_ ]?key|access[-_ ]?key|^(?:\.codex|\.gemini|\.antigravity|\.config|\.vault|\.gcloud)$|(?:^|[-._ ])(?:id_rsa|id_dsa|id_ecdsa|id_ed25519|dockerconfigjson|keystore|wallet)(?:$|[-._ ])|\.(?:pem|p12|pfx|key|crt|der|cer|jks|kdbx|sqlite3?|db)(?:$|[.-]))`)
	storageName = regexp.MustCompile(`(?i)(?:^|[-._ ])(?:env|auth|oauth2?|cookies?|tokens?|private|keys?|ssh|aws|gnupg|kube|netrc|npmrc|pypirc)(?:$|[-._ ])`)
	sourceName  = regexp.MustCompile(`(?i)\.(?:go|[cm]?[jt]sx?|py|rb|rs|swift|java|kt|c|cc|cpp|h|hpp|css|html|vue)$`)
	binaryName  = regexp.MustCompile(`(?i)\.(?:png|jpe?g|gif|webp|ico|pdf|zip|gz|bz2|xz|7z|tar|jar|apk|so|dll|exe|o|a|class|pyc|bin|wasm|mp[34]|mov|woff2?|ttf|p8|p7b)$`)
)

const maxPathBytes = 1024

// SafePath applies only to slash-delimited, workspace-relative display names.
// A source file like src/auth/token.go is different from a saved token.json.
func SafePath(name string) bool {
	if len(name) > maxPathBytes || name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:") ||
		strings.ContainsFunc(name, textsafe.Unsafe) || strings.ContainsFunc(name, invisible) ||
		PrivateFile(name) || !SafeText(name) {
		return false
	}
	source := sourceName.MatchString(name)
	for part := range strings.SplitSeq(name, "/") {
		if strings.TrimSpace(part) != part || privateName.MatchString(part) ||
			(!source || strings.HasPrefix(part, ".")) && storageName.MatchString(part) {
			return false
		}
	}
	return true
}

func BinaryPath(name string) bool {
	return binaryName.MatchString(name)
}
