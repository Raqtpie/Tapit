package cc

import (
	"fmt"
	"os"
	"path"
)

// The first argument is a one-word marker. Never expand the user's message
// as skill instructions or grant tools to these single-turn commands.
const turnSkillTemplate = `---
description: Apply the selected %[1]s effort to one Tapit message.
disable-model-invocation: true
effort: %[1]s
---
$ARGUMENTS[0]
`

var turnSkillLevels = [...]string{"medium", "high"}

func turnSkillFiles() []string {
	files := make([]string, len(turnSkillLevels))
	for i, level := range turnSkillLevels {
		files[i] = "skills/effort-" + level + "/SKILL.md"
	}
	return files
}

// stageTurnSkills is called on a fresh plugin staging tree, never the user's
// installed copy. The same relative names are used to verify the plugin cache.
func stageTurnSkills(modRoot string) error {
	root, err := os.OpenRoot(modRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	if err := root.Mkdir("skills", 0700); err != nil {
		return err
	}
	for i, file := range turnSkillFiles() {
		if err := root.Mkdir(path.Dir(file), 0700); err != nil {
			return err
		}
		if err := root.WriteFile(file, []byte(fmt.Sprintf(turnSkillTemplate, turnSkillLevels[i])), 0600); err != nil {
			return err
		}
	}
	return nil
}
