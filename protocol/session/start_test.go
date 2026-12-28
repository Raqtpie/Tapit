package session

import (
	"strings"
	"testing"
)

func TestInitialDisplayTitle(t *testing.T) {
	prefix := strings.Repeat("字", 21) + "🌿"
	for text, want := range map[string]string{"\thello   \n world ": "hello world", prefix: prefix, prefix + "新": prefix + "…", "": "", strings.Repeat("a", 23): strings.Repeat("a", 22) + "…"} {
		if v := FirstTitle(text); v != want {
			t.Fatalf("unexpected title %q", v)
		}
	}
	if (Start{Agent: "cc", Project: GeneralProject, Text: " \t "}).Valid() || (Start{Agent: "codex", Project: "", Text: "new"}).Valid() {
		t.Fatal("missing content or scope was accepted")
	}
}

func TestStartDefaultRequiresUniqueAvailableChoiceAndCreation(t *testing.T) {
	s := Snapshot{
		Agent: "agy", Sessions: []Info{},
		Projects: []Project{{ID: "p", CanCreate: true}},
		Models:   []Model{{ID: "neon", Efforts: []string{"low", "xhigh"}}, {ID: "solo"}},
	}
	for _, tc := range []struct {
		model, effort string
		ok            bool
	}{
		{"neon", "xhigh", true}, {"solo", "", true}, {"neon", "", false}, {"solo", "low", false},
		{"neon", "high", false}, {"unknown", "low", false}, {"", "", false},
	} {
		s.StartDefault = &StartDefault{Model: tc.model, Effort: tc.effort}
		if s.Valid() != tc.ok {
			t.Errorf("unexpected validation for %+v", tc)
		}
	}
	s.StartDefault = &StartDefault{Model: "neon", Effort: "low"}
	s.Projects[0].CanCreate = false
	if s.Valid() {
		t.Fatal("read-only scope was offered a new chat default")
	}
	s.Projects[0].CanCreate = true
	s.Models = append(s.Models, s.Models[0])
	if s.Valid() {
		t.Fatal("ambiguous model")
	}
}
