package attachment

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseOnlyExactFileTrailers(t *testing.T) {
	const id = "0123456789abcdef0123456789abcdef"
	base := "/home/demo/.cache/Tapit/uploads/" + id + "/data/"
	unix := base + "file with spaces.txt"
	windows := `C:\user\cache\Tapit\uploads\` + id + `\data\报告.pdf`
	const body = "check\nall"
	prefix, paths := ParsePaths(body + Heading + unix + "\n" + windows)
	if prefix != body || !reflect.DeepEqual(paths, []string{unix, windows}) {
		t.Fatal("changed path or message")
	}
	for _, bad := range []string{
		"", "relative/Tapit/uploads/" + id + "/data/f", "https://example.invalid" + unix, "file://" + unix, "c:folder" + unix,
		base, base + "..", base + "dir/file", base + "dir/../f", base + "file\u202efoo", base + "file:part", base + "x\\other",
		unix + "\nnotice", unix + "\n", unix + "\nnot a path", strings.Replace(unix, id, "abc", 1), strings.Replace(unix, id, strings.ToUpper(id), 1),
		strings.Repeat(unix+"\n", MaxAttachments) + unix,
	} {
		input := body + Heading + bad
		if p, files := ParsePaths(input); p != input || files != nil {
			t.Errorf("unexpected recognition for %q", bad)
		}
	}
}
