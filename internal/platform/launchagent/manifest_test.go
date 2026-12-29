package launchagent

import (
	"strings"
	"testing"
)

// Original 0.2.x daemon format, compact and with self-closing booleans.
const original = `<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>Label</key><string>dev.tapit.daemon</string>
<key>ProgramArguments</key><array><string>/a &amp; b/daemon-service/tapit</string><string>--home</string><string>/a &amp; b</string><string>daemon</string></array>
<key>LimitLoadToSessionType</key><string>Aqua</string>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
<key>ExitTimeOut</key><integer>15</integer>
<key>ThrottleInterval</key><integer>5</integer>
</dict></plist>
`

var sample = Job{Label: "dev.tapit.daemon", Executable: "/a & b/daemon-service/tapit", Home: "/a & b", Command: "daemon", ExitTimeout: 15, Throttle: 5}

func TestLaunchAgentEquivalence(t *testing.T) {
	equivalent := strings.NewReplacer(
		"<plist", "<!"+appleDTD+">\n<!-- comment -->\n<plist",
		"&amp;", "&#38;",
		"<key>RunAtLoad</key><true/>", "<key>ThrottleInterval</key>\n<integer>5</integer>",
		"<key>ThrottleInterval</key><integer>5</integer>", "<key>RunAtLoad</key><true></true>",
	).Replace(original)
	for _, raw := range []string{original, equivalent, string(sample.Manifest())} {
		if !sample.matches([]byte(raw)) {
			t.Fatal("did not recognize an equivalent job", raw)
		}
	}
	dock := Job{Label: "dev.tapit.codex", Executable: "/a & b/codex-dock/tapit", Home: sample.Home, Command: "__codex-dock", RestartOnFailure: true, ExitTimeout: 20, Throttle: 4}
	legacy := strings.NewReplacer("dev.tapit.daemon", dock.Label, "daemon-service", "codex-dock", ">daemon<", ">__codex-dock<",
		"<key>KeepAlive</key><true/>", "<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>",
		">15<", ">20<", ">5<", ">4<").Replace(original)
	if !dock.matches([]byte(legacy)) || sample.matches([]byte(legacy)) || dock.matches([]byte(original)) ||
		dock.matches([]byte(strings.ReplaceAll(legacy, "<false/>", "<true/>"))) {
		t.Fatal("legacy Dock worker or its restart condition was misidentified")
	}
}

func TestLaunchdBooleanSyntax(t *testing.T) {
	for _, restart := range []bool{false, true} {
		job := sample
		job.RestartOnFailure = restart
		job.Home += "/<true></true> and <false></false>"
		raw := string(job.Manifest())
		if !job.matches([]byte(raw)) || strings.Contains(raw, "<true>") || strings.Contains(raw, "<false>") ||
			!strings.Contains(raw, "<true/>") || strings.Contains(raw, "<false/>") != restart {
			t.Fatal("launchd requires self-closing boolean tags, with path text unchanged", raw)
		}
		// Legacy manifests must still be recognized for removal.
		legacy := strings.NewReplacer("<true/>", "<true></true>", "<false/>", "<false></false>").Replace(raw)
		if !job.matches([]byte(legacy)) {
			t.Fatal("could not identify the previous manifest")
		}
	}
}

func TestRejectModifiedJob(t *testing.T) {
	for _, pair := range [][2]string{
		{"dev.tapit.daemon", "dev.tapit.other"},
		{"/daemon-service/tapit", "/daemon-service/../tapit"},
		{">--home<", ">--other<"},
		{"</array>", "<string>--env</string></array>"},
		{">daemon<", "> daemon<"},
		{"<key>ExitTimeOut</key>", "<key>ThrottleInterval</key>"},
		{"<integer>15</integer>", "<string>15</string>"},
		{"<integer>15</integer>", "<integer>-1</integer>"},
		{"<integer>15</integer>", "<integer>xx</integer>"},
		{"<integer>15</integer>", "<integer><true/>15</integer>"},
		{"<key>Label</key><string>dev.tapit.daemon</string>", ""},
		{"<key>Label</key>", "<key>ProgramArguments</key>"},
		{"<key>ProgramArguments</key>", "<key>Program</key>"},
		{"<string>/a &amp; b</string>", "<string>/home/other</string>"},
		{"<dict>", "<dict><key>Label</key><string>dev.tapit.daemon</string>"},
		{"<dict>", "<dict><key>StandardErrorPath</key><string>/tmp/log</string>"},
		{"<dict>", "<dict><key>WorkingDirectory</key><string>/tmp</string>"},
		{"<dict>", "<dict><key>BundleProgram</key><string>/tmp/other</string>"},
		{"<dict>", "<dict><key>ProcessType</key><dict/>"},
		{"<dict>", "<dict><key>ProcessType</key><string>Background</string><key>ProcessType</key><string>Adaptive</string>"},
		{"<true/>", "<false/>"},
		{"<true/>", "<true>no</true>"},
		{"<dict>", "<dict><key>Program</key><string>/another</string>"},
		{"<dict>", "<dict><key>EnvironmentVariables</key><dict/>"},
		{"<dict>", "<dict x='y'>"},
		{"<dict>", "<dict><?unknown?>"},
		{"<dict>", "<dict xmlns='other'>"},
		{"<plist ", "<!DOCTYPE plist SYSTEM 'foreign'><plist "},
		{"</plist>", "</plist><plist/>"},
		{"</plist>", "</plist>not whitespace"},
		{"</plist>", "</plist>" + strings.Repeat(" ", maxManifest)},
	} {
		mutated := strings.Replace(original, pair[0], pair[1], 1)
		if mutated == original || sample.matches([]byte(mutated)) {
			t.Errorf("unsafe change accepted %q", pair[0])
		}
	}
	bad := sample
	bad.Home += "\x00"
	if len(bad.Manifest()) != 0 {
		t.Fatal("encoded a different profile")
	}
}

func TestOwnershipAcrossReleases(t *testing.T) {
	minimal, _, _ := strings.Cut(original, "<key>LimitLoadToSessionType</key>")
	minimal += "</dict></plist>"
	for _, raw := range []string{
		minimal,
		strings.ReplaceAll(original, "<integer>15</integer>", "<integer>30</integer>"),
		strings.ReplaceAll(original, "<integer>5</integer>", "<integer> 45 </integer>"),
		strings.Replace(original, "<dict>", "<dict><key>ProcessType</key><string>Background</string><key>LowPriorityIO</key><true/><key>Nice</key><integer>10</integer>", 1),
	} {
		if !sample.matches([]byte(raw)) {
			t.Errorf("failed to recognize compatible release: %s", raw)
		}
	}
}

func TestDetachedOneShot(t *testing.T) {
	job := sample
	job.Once = true
	raw := job.Manifest()
	if !job.matches(raw) || sample.matches(raw) || job.matches(sample.Manifest()) ||
		!strings.Contains(string(raw), "LaunchOnlyOnce") ||
		job.matches([]byte(strings.Replace(string(raw), "<false/>", "<true/>", 1))) {
		t.Fatal("one-shot and permanent jobs must never be interchangeable", string(raw))
	}
}
