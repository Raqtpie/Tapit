package codex

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"tapit/internal/agents/stepdetail"
	"tapit/protocol"
)

// App Server renders commands as e.g. /bin/zsh -c 'echo probe'. Strip only
// an unambiguous, complete wrapper. Never evaluate, expand or rerun the text.
func displayedCommand(raw string) string {
	shell, rest, _ := strings.Cut(raw, " ")
	switch shell {
	case "/bin/bash", "/bin/zsh", "/bin/sh":
		flag, body, ok := strings.Cut(rest, " ")
		if !ok || flag != "-c" && flag != "-lc" || len(body) < 2 || body[0] != body[len(body)-1] {
			return ""
		}
		text := body[1 : len(body)-1]
		switch body[0] {
		case '\'':
			if !strings.ContainsRune(text, '\'') {
				return text
			}
		case '"':
			if !strings.ContainsAny(text, "\"\\$`") {
				return text
			}
		}
		return ""
	}
	return raw
}

var (
	sedRange  = regexp.MustCompile(`^sed -n (?:'([1-9][0-9]*(?:,[1-9][0-9]*)?)p'|"([1-9][0-9]*(?:,[1-9][0-9]*)?)p"|([1-9][0-9]*(?:,[1-9][0-9]*)?)p)$`)
	headRange = regexp.MustCompile(`^head -(?:n )?([1-9][0-9]*)$`)
	tailRange = regexp.MustCompile(`^tail -n (\+?)([1-9][0-9]*)$`)
)

// A host "read" label alone does not establish line numbers, or even that a
// pipeline's entire output belongs to that one file. Match the exact operand
// against the host path and require a single, recognizable read command.
func observedRange(command, operand string) (first, limit int, ok bool) {
	if operand == "" || strings.HasPrefix(operand, "-") || strings.ContainsAny(operand, "\"'`\\$;|&<>*?[]{}()!\n\r\t") {
		return
	}
	var op string
	for _, filename := range []string{operand, "./" + operand, "'" + operand + "'", "\"" + operand + "\""} {
		if strings.Contains(operand, " ") && filename[0] != '\'' && filename[0] != '"' {
			continue
		}
		if prefix, found := strings.CutSuffix(command, " "+filename); found {
			op = prefix
			break
		}
	}
	if op == "cat" || op == "cat --" {
		return 1, 0, true
	}
	parse := func(s string) int {
		n, err := strconv.ParseUint(s, 10, 31)
		if err != nil {
			return 0
		}
		return int(n)
	}
	if m := headRange.FindStringSubmatch(op); m != nil {
		n := parse(m[1])
		return 1, n, n != 0
	}
	if m := tailRange.FindStringSubmatch(op); m != nil {
		n := parse(m[2])
		if m[1] == "+" {
			return n, 0, n != 0
		}
		// tail -n N specifies a count, not the first source line.
		return 0, n, n != 0
	}
	if m := sedRange.FindStringSubmatch(op); m != nil {
		start, end, span := strings.Cut(m[1]+m[2]+m[3], ",")
		lo, hi := parse(start), parse(start)
		if span {
			hi = parse(end)
		}
		return lo, hi - lo + 1, lo > 0 && hi >= lo
	}
	return
}

func (p project) commandDetail(step protocol.TurnStep, i item) protocol.TurnStep {
	if step.Status == "cancelled" || i.Command == "" {
		return step
	}
	cwd := i.Cwd
	if cwd == "" {
		cwd = p.Dir
	}
	if cwd != p.Dir && (!filepath.IsAbs(cwd) || p.changeName(cwd) == "") {
		// Outside the bound root, never return command text, paths or
		// output. A fixed action category is safe even for wrapped calls.
		if step.Tool == "command" {
			step.Summary = stepdetail.SetupAction(i.Command)
		}
		return step
	}
	cmd := displayedCommand(i.Command)
	if cmd == "" {
		if step.Tool == "command" {
			step.Summary = stepdetail.SetupAction(i.Command)
		}
		return step
	}
	switch step.Tool {
	case "command":
		step.Command = cmd
		if step.Status != "running" {
			step.Output = i.AggregatedOutput
		}
	case "read":
		if step.Status != "completed" || step.Summary == "" || len(i.CommandActions) != 1 || i.AggregatedOutput == "" {
			return step
		}
		path := i.CommandActions[0].Path
		if !filepath.IsAbs(path) {
			if !filepath.IsLocal(path) || filepath.Clean(path) != path {
				return step
			}
			path = filepath.Join(cwd, path)
		}
		name := p.changeName(path)
		operand, err := filepath.Rel(cwd, path)
		if name == "" || err != nil || !filepath.IsLocal(operand) {
			return step
		}
		first, limit, ok := observedRange(cmd, filepath.ToSlash(operand))
		if !ok {
			// An absolute operand is also unambiguous once changeName has
			// established it is the same file inside this project.
			first, limit, ok = observedRange(cmd, filepath.ToSlash(path))
		}
		if !ok {
			return step
		}
		// A requested end line can be past EOF. Count only actual host
		// output, without opening the user's file or guessing missing text.
		n := strings.Count(strings.TrimSuffix(i.AggregatedOutput, "\n"), "\n") + 1
		if limit > 0 && n > limit {
			return step
		}
		if first > 0 {
			name += ":" + strconv.Itoa(first)
			if n > 1 {
				name += "-" + strconv.Itoa(first+n-1)
			}
		}
		if len(name) > protocol.MaxStepSummaryBytes {
			return step
		}
		if _, valid := protocol.StepReadPath(name); !valid {
			return step
		}
		candidate := step
		candidate.Summary, candidate.Output = name, i.AggregatedOutput
		checked := stepdetail.Sanitize(candidate)
		if checked.Output == "" {
			return step
		}
		return checked
	}
	return stepdetail.Sanitize(step)
}
