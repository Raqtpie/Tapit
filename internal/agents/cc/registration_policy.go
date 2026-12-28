package cc

import (
	"path/filepath"
	"regexp"
	"strings"
)

// Run only the local plugin manager, never a model CLI. Use an empty HOME and
// deny account services and network access. A missing sandbox is a hard error.
const registrationProfile = `(version 1)
(allow default)
(deny network*)
(deny mach-lookup (global-name-regex #"^com[.]apple[.](security|trustd|authd|accountsd|akd|sharedfilelist|launchservices|tccd|secd)"))
(deny file-read* file-write*)
(deny process-exec (literal "/usr/bin/security") (literal "/usr/bin/osascript") (literal "/usr/bin/open"))
(allow file-read* (literal (param "CLI")) (literal (param "PROJECT")) (literal (param "LOCAL")) (subpath (param "SOURCE"))
 (subpath "/System") (subpath "/usr") (subpath "/bin") (subpath "/sbin") (subpath "/dev")
 (literal "/") (literal "/private") (literal "/private/tmp") (literal "/tmp")
 (literal "/var") (literal "/etc") (literal "/private/etc") (literal "/private/etc/localtime")
 (literal "/private/etc/hosts") (subpath "/private/var/db/timezone") (subpath "/Library/Apple"))
(allow file-read* file-write* (subpath (param "TMP")) (literal "/dev/null") (literal "/dev/tty"))
(allow file-read-metadata (literal "/Users") (literal (param "USER")) (literal (param "PROJECT"))
 (literal (param "CONFIG")) (literal (param "PLUGINS")) (literal (param "CACHE"))
 (literal (param "MARKETS")) (literal (param "DATA")) (literal (param "LOCAL")))
(allow file-write-create (literal (param "CACHE")) (literal (param "MARKETS")) (literal (param "LOCAL")))
(allow file-read* file-write*
 (subpath (param "OWN_CACHE")) (subpath (param "OWN_MARKET")) (subpath (param "OWN_DATA"))
 (regex #"^@BASE@/[.]?(known_marketplaces|installed_plugins)([.]json)?([.][-A-Za-z0-9_]+)*$")
 (regex #"^@BASE@/cache/temp_local_[0-9]+_[a-z0-9]+(/.*)?$")
 (regex #"^@LOCAL@/[.]?settings[.]local[.]json([.][-A-Za-z0-9_]+)*$"))
`

func registrationPolicy(base, local string) (string, error) {
	for _, name := range []string{base, local} {
		if !filepath.IsAbs(name) || strings.ContainsAny(name, "\"\\\r\n\x00") {
			return "", errInactive
		}
	}
	return strings.NewReplacer("@BASE@", regexp.QuoteMeta(base), "@LOCAL@", regexp.QuoteMeta(local)).Replace(registrationProfile), nil
}
