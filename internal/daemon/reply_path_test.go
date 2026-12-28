package daemon

import "testing"

func TestReplyPathPlatforms(t *testing.T) {
	for _, tc := range []struct {
		win       bool
		raw, want string
	}{
		{false, "/work/src/a.go#L12", "/work/src/a.go"},
		{false, "file:///tmp/a%20b.txt", "/tmp/a b.txt"},
		{false, "/a/.codex/visualizations/1/v.html", "/a/.codex/visualizations/1/v.html"},
		{false, "/a/.gemini/antigravity/brain/run/p.png", "/a/.gemini/antigravity/brain/run/p.png"},
		{false, "/a/.codex/state.json", ""}, {false, "/a/.gemini/config.json", ""},
		{false, "/a/.codex/visualizations/1/.codex/private.json", ""},
		{false, "file:///etc/%00x", ""}, {false, "/tmp/a/../b", ""},
		{false, "//host/path", ""}, {false, "D:/project/a.go", ""},
		{true, "d:\\repo\\ui\\foo.ts#L8", "D:/repo/ui/foo.ts"},
		{true, "file:///C:/dev/a%20b.txt", "C:/dev/a b.txt"},
		{true, "D:%5csrc%5cx.ts", "D:/src/x.ts"},
		{true, "C:\\.CODEX\\Visualizations\\a.html", "C:/.CODEX/Visualizations/a.html"},
		{true, "D:\\m\\.Gemini\\Antigravity\\brain\\i.png", "D:/m/.Gemini/Antigravity/brain/i.png"},
		{true, "C:\\.CODEX\\config.toml", ""}, {true, "C:/m/.Gemini/preferences.json", ""},
		{true, "C:\\repo\\.env.local", ""}, {true, "D:/repo\\..\\out", ""},
		{true, "file://host/share/a", ""}, {true, "\\\\host\\share\\a", ""},
		{true, "D:/", ""}, {true, "C:file.md", ""}, {true, "C:/src/a:b", ""},
	} {
		if got := replyPath(tc.raw, tc.win); got != tc.want {
			t.Errorf("windows=%v %q got %q, want %q", tc.win, tc.raw, got, tc.want)
		}
	}
}
