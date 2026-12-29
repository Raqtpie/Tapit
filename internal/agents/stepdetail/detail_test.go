package stepdetail

import (
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"tapit/protocol"
)

func commandStep(command, output string) protocol.TurnStep {
	return protocol.TurnStep{SessionID: "s", TurnID: "t", StepID: "one", Sequence: 1, Type: "tool", Tool: "command", Summary: "public", Status: "completed", Command: command, Output: output}
}

func check(t *testing.T, step protocol.TurnStep) protocol.TurnStep {
	t.Helper()
	got := Sanitize(step)
	if !reflect.DeepEqual(got, Sanitize(got)) {
		t.Fatal("Sanitize changed its own result")
	}
	if !got.Valid() {
		t.Fatal("invalid sanitized step")
	}
	return got
}

func TestPublicDetails(t *testing.T) {
	for _, cmd := range []string{"echo probe", "git status", "git status --short", "pwd", "go test ./...", "cat src/demo.go", "printf 'probe\\n'", "ls -la", "mkdir -p example", "rg -n 'check' src", "echo 你好"} {
		step := commandStep(cmd, "probe\n")
		if got := check(t, step); got != step {
			t.Errorf("lost public command %q", cmd)
		}
	}
	for _, name := range []string{"main.go", "src/main.go:2", "src/项目/main.go:1-7", "read me.txt"} {
		step := commandStep("", "1→ sample\r\n2→\tline 2\n")
		step.Tool, step.Summary = "read", name
		if got := check(t, step); got != step {
			t.Errorf("lost file result for %q", name)
		}
	}
}

func TestPrivateSetupRetainsOnlyFixedAction(t *testing.T) {
	for _, verb := range []string{"go test", "npm run", "rg", "python3"} {
		raw := "umask 077; export A=/private/tmp/example;export PATH=\"$HOME/bin:$PATH\";" + verb + " --secret hidden"
		step := commandStep(raw, "private output")
		step.Summary = ""
		got := check(t, step)
		if got.Command != "" || got.Output != "" || got.Summary != verb {
			t.Error("unsafe or missing action", verb)
		}
	}
	if SetupAction("export KEY=hidden;arbitrary-private-tool value") != "" {
		t.Fatal("unknown action")
	}
}

func TestUnsafeCommandNeverLeaksAssociatedOutput(t *testing.T) {
	for _, c := range []string{
		"cat .env", "cat src/.env.local", "cat config/credentials.json", "cat ../foo", "cat ~/.ssh/id_rsa",
		"cat /private/example", "cat C:\\Users\\demo\\.ssh\\id_rsa", "echo $HOME", "echo ${TOKEN}", "env", "printenv",
		"git status && history", "echo x; security test", "cat example.pem", "cat photo.png", "echo \u202eunsafe",
		"{\"command\":\"echo probe\"}", "[\"echo\",\"probe\"]", "echo test\x00", "git config --list",
		"echo " + strings.Repeat("x", 1100) + " && cat .env",
	} {
		s := commandStep(c, "do not relay")
		s.Truncated = true
		if got := check(t, s); got != clearDetail(s) {
			t.Errorf("unfiltered unsafe command %q", c)
		}
	}
}

func TestUnsafeOutputKeepsSafeCommandOnly(t *testing.T) {
	for i, result := range []string{
		"Authorization: Bearer synthetic", "api_key = demo", "<thinking>private</thinking>", "{\"tool_input\":{\"a\":1}}",
		"{\"type\":\"reasoning\",\"content\":\"hidden\"}", "<|analysis|>hidden", "[thinking]hidden", "../private/file", "cert.pem",
		"{\"reasoning_content\":\"example\"}", "{\"command\":\"echo probe\"}", "\x1b[31mvalue", "\u2066sample",
		"1→/private/tmp/item", "line1\rline2", "data\x00data",
		string([]byte{0xff, 0xfe}), strings.Repeat("Aa09", 20),
	} {
		s := commandStep("echo probe", result)
		s.Truncated = true
		got := check(t, s)
		if got.Command != s.Command || got.Output != "" || got.Truncated || got.Summary != s.Summary {
			t.Errorf("unsafe output forwarded or safe command omitted at case %d", i)
		}
	}
	for _, name := range []string{"", "src/.env", "folder/key.pem", "../foo", "/tmp/test", "foo:3-2", "src/file.zip", "dir/id_rsa", "secret.txt", "e.bin"} {
		s := commandStep("", "result")
		s.Tool, s.Summary = "read", name
		if got := check(t, s); got.Output != "" || got.Truncated {
			t.Errorf("unsafe result for %q", name)
		}
	}
	for _, tool := range []string{"read", "write", "edit", "other", "web", "search", "agent"} {
		s := commandStep("echo probe", "result")
		s.Tool = tool
		if got := check(t, s); got != clearDetail(s) {
			t.Errorf("command appeared under %s", tool)
		}
	}
}

func TestSanitizeClipsPublicUTF8AfterCheckingEntireText(t *testing.T) {
	s := commandStep("echo "+strings.Repeat("测", 600), strings.Repeat("文", 2400))
	got := check(t, s)
	if got.Command == "" || got.Output == "" || !got.Truncated || len(got.Command) > protocol.MaxStepCommandBytes ||
		len(got.Output) > protocol.MaxStepOutputBytes || !utf8.ValidString(got.Output) ||
		!strings.HasPrefix(s.Command, got.Command) || !strings.HasPrefix(s.Output, got.Output) {
		t.Fatal("failed to clip a UTF-8 excerpt")
	}
}

func TestBoundAccountsForEscapesAndPrioritizesRecentSteps(t *testing.T) {
	for _, text := range []string{strings.Repeat("x", 4096), strings.Repeat("<>&", 1300), strings.Repeat("语\t\n", 800)} {
		var rows []protocol.TurnStep
		for i := 1; i <= protocol.MaxTurnSteps; i++ {
			s := commandStep("echo probe", text)
			s.StepID, s.Sequence = strconv.Itoa(i), int64(i)
			s.DurationMS = new(int64(i))
			rows = append(rows, s)
		}
		original := slices.Clone(rows)
		got := Bound(rows)
		if !reflect.DeepEqual(original, rows) || len(got) != len(rows) || !reflect.DeepEqual(got, Bound(got)) {
			t.Fatal("mutated input, lost summary or changed prior result")
		}
		slices.Reverse(rows)
		flipped := Bound(rows)
		slices.Reverse(flipped)
		if !reflect.DeepEqual(got, flipped) || got[len(got)-1].Output == "" || got[0].DetailBytes() != 0 {
			t.Fatal("lost priority by sequence")
		}
		for i := range original {
			original[i] = clearDetail(original[i])
		}
		before, _ := json.Marshal(original)
		after, _ := json.Marshal(got)
		if len(after)-len(before) > protocol.MaxStepDetailBytes {
			t.Fatal("overflowed JSON budget")
		}
		frame := protocol.Frame{ID: "one", Body: protocol.SessionSteps{SessionID: "s", TurnID: "t", Steps: got}}
		raw, err := frame.Encode()
		if err != nil {
			t.Fatal(err)
		}
		if _, err = protocol.Decode(raw); err != nil {
			t.Fatal(err)
		}
		*got[0].DurationMS = 0
		if *rows[len(rows)-1].DurationMS != 1 {
			t.Fatal("shared adapter storage")
		}
	}
}

func TestBoundPreservesSummariesNearFrameLimit(t *testing.T) {
	items := make([]protocol.TurnStep, protocol.MaxTurnSteps)
	for i := range items {
		s := commandStep("echo probe", strings.Repeat("x", 2048))
		s.Sequence, s.StepID, s.Summary = int64(i+1), strconv.Itoa(i), strings.Repeat("&", 402)
		items[i] = s
	}
	steps := Bound(items)
	if len(steps) != len(items) || steps[0].Summary != items[0].Summary || steps[len(steps)-1].Output == "" {
		t.Fatal("summaries or latest detail lost")
	}
	body := protocol.SessionSteps{SessionID: "s", TurnID: "t", Steps: steps}
	id := strings.Repeat("&", 128)
	if _, err := (protocol.Frame{ID: id, ReplyTo: id, Body: body}).Encode(); err != nil {
		t.Fatal("optional detail invalidated base snapshot", err)
	}
}

func TestPublicWorkspaceCommandsAndRedactedOutput(t *testing.T) {
	hash := strings.Repeat("a1b2c3d4", 5)
	for command, want := range map[string]string{
		"go build /work/src/main.go":    "go build /work/src/main.go",
		`go build C:\work\src\main.go`:  `go build C:\work\src\main.go`,
		"cat /Users/demo/work/app.go":   "cat [home]/work/app.go",
		`cat C:\Users\demo\work\app.go`: `cat [home]\work\app.go`,
		"git show " + hash:              "git show " + hash,
		"cat src/auth/token.go":         "cat src/auth/token.go",
	} {
		s := commandStep(command, "start\npassword = synthetic\n"+hash+"\nend")
		if got := check(t, s); got.Command != want || got.Output != "start\n[redacted]\n"+hash+"\nend" || got.Truncated {
			t.Errorf("unexpected workspace detail for %q", command)
		}
	}
	for _, cmd := range []string{"cat /work/.env.local", `cat C:\work\.ssh\config`, "cat /home/test/.aws/config",
		"git show --token " + hash, "cat /work/credentials.json", "echo api_key=synthetic", "cat /work/../out", "cat /work/id_ed25519"} {
		s := commandStep(cmd, "synthetic")
		if got := check(t, s); got != clearDetail(s) {
			t.Errorf("unsafe command detail for %q", cmd)
		}
	}
}

func TestStandaloneSummaryPrivacy(t *testing.T) {
	raw := commandStep("", "")
	raw.Type, raw.Tool, raw.Summary = "summary", "", "<thinking>synthetic</thinking>"
	tool := commandStep("", "")
	tool.Sequence, tool.StepID, tool.Summary = 2, "two", `{"args":{"path":"synthetic"}}`
	steps := Bound([]protocol.TurnStep{raw, tool})
	if len(steps) != 1 || steps[0].Summary != "" || steps[0].Tool != "command" || !steps[0].Valid() {
		t.Fatal("raw fields leaked or public tool status lost")
	}
}
