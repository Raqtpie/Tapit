// Package launchagent encodes and identifies Tapit launchd jobs.
package launchagent

import (
	"bytes"
	"encoding/xml"
	"io"
	"strconv"
	"strings"
)

const maxManifest = 8192

type Job struct {
	Label, Executable, Home, Command string
	RestartOnFailure                 bool
	Once                             bool
	ExitTimeout, Throttle            int
}

type element struct {
	XMLName xml.Name
	Version string    `xml:"version,attr,omitempty"`
	Text    string    `xml:",chardata"`
	Items   []element `xml:",any"`
}

func value(tag, text string) element {
	return element{XMLName: xml.Name{Local: tag}, Text: text}
}
func key(name string) element { return value("key", name) }
func str(text string) element { return value("string", text) }
func group(tag string, items ...element) element {
	return element{XMLName: xml.Name{Local: tag}, Items: items}
}

func (j Job) document() element {
	keep := value("true", "")
	if j.RestartOnFailure {
		keep = group("dict", key("SuccessfulExit"), value("false", ""))
	}
	if j.Once {
		keep = value("false", "")
	}
	root := group("plist", group("dict",
		key("Label"), str(j.Label),
		key("ProgramArguments"), group("array", str(j.Executable), str("--home"), str(j.Home), str(j.Command)),
		key("LimitLoadToSessionType"), str("Aqua"),
		key("RunAtLoad"), value("true", ""),
		key("KeepAlive"), keep,
		key("ExitTimeOut"), value("integer", strconv.Itoa(j.ExitTimeout)),
		key("ThrottleInterval"), value("integer", strconv.Itoa(j.Throttle)),
	))
	if j.Once {
		root.Items[0].Items = append(root.Items[0].Items, key("LaunchOnlyOnce"), value("true", ""))
	}
	root.Version = "1.0"
	return root
}

func (j Job) Manifest() []byte {
	data, err := xml.MarshalIndent(j.document(), "", "  ")
	if err != nil {
		return nil
	}
	// launchd rejects paired boolean tags even though plutil accepts them.
	// The encoder escapes literal '<' in all string values, so only the two
	// empty structural elements can match here.
	data = bytes.ReplaceAll(data, []byte("<true></true>"), []byte("<true/>"))
	data = bytes.ReplaceAll(data, []byte("<false></false>"), []byte("<false/>"))
	raw := append(append([]byte(xml.Header), data...), '\n')
	// encoding/xml can replace invalid path bytes. Never persist an argument
	// that launchd would interpret differently from this job's path.
	if !j.matches(raw) {
		return nil
	}
	return raw
}

// Only Label and the complete ordered invocation establish identity. A new
// release may add scheduling metadata or tune its timings. Never treat arbitrary
// launchd controls (e.g. Program, EnvironmentVariables, IO paths) as metadata:
// the same check guards both removal and bootstrap of an existing manifest.
func (j Job) ownsDocument(root element) bool {
	if root.XMLName.Local != "plist" || root.Version != "1.0" || !root.blank() || len(root.Items) != 1 {
		return false
	}
	d := root.Items[0]
	if d.XMLName.Local != "dict" || !d.blank() || len(d.Items)%2 != 0 {
		return false
	}
	seen := make(map[string]bool)
	for i := 0; i < len(d.Items); i += 2 {
		k, v := d.Items[i], d.Items[i+1]
		if k.XMLName.Local != "key" || len(k.Items) != 0 || seen[k.Text] || !j.field(k.Text, v) {
			return false
		}
		seen[k.Text] = true
	}
	return seen["Label"] && seen["ProgramArguments"] && (!j.Once || seen["LaunchOnlyOnce"] && seen["KeepAlive"] && seen["RunAtLoad"])
}

func (v element) blank() bool {
	return strings.Trim(v.Text, " \t\r\n") == ""
}

func (v element) scalar(tag, text string) bool {
	return v.XMLName.Local == tag && len(v.Items) == 0 && v.Text == text
}

func (j Job) field(name string, v element) bool {
	switch name {
	case "Label":
		return v.scalar("string", j.Label)
	case "ProgramArguments":
		args := []string{j.Executable, "--home", j.Home, j.Command}
		if v.XMLName.Local != "array" || !v.blank() || len(v.Items) != len(args) {
			return false
		}
		for i, arg := range args {
			if !v.Items[i].scalar("string", arg) {
				return false
			}
		}
		return true
	case "LimitLoadToSessionType":
		return v.scalar("string", "Aqua")
	case "LaunchOnlyOnce":
		return j.Once && v.scalar("true", "")
	case "KeepAlive":
		if j.Once {
			return !j.RestartOnFailure && v.scalar("false", "")
		}
		if j.RestartOnFailure {
			return v.XMLName.Local == "dict" && v.blank() && len(v.Items) == 2 &&
				v.Items[0].scalar("key", "SuccessfulExit") && v.Items[1].scalar("false", "")
		}
		return v.scalar("true", "")
	case "RunAtLoad":
		return v.scalar("true", "")
	case "ExitTimeOut", "ThrottleInterval", "TimeOut", "Nice":
		n, err := strconv.ParseInt(strings.Trim(v.Text, " \t\r\n"), 10, 32)
		if v.XMLName.Local != "integer" || len(v.Items) != 0 || err != nil {
			return false
		}
		if name == "Nice" {
			return n >= -20 && n <= 20
		}
		return n >= 0
	case "ProcessType":
		return v.scalar("string", "Background") || v.scalar("string", "Standard") ||
			v.scalar("string", "Interactive") || v.scalar("string", "Adaptive")
	case "LowPriorityIO", "LegacyTimers":
		return v.scalar("true", "") || v.scalar("false", "")
	}
	return false
}

const appleDTD = `DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd"`

func (j Job) matches(raw []byte) bool {
	if len(raw) > maxManifest {
		return false
	}
	// Unmarshal alone skips trailing documents, directives and attributes.
	// Allow the optional standard declaration and Apple DTD, never custom DTDs.
	d := xml.NewDecoder(bytes.NewReader(raw))
	seen, header, dtd, depth := false, false, false, 0
	for {
		t, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return false
		}
		switch x := t.(type) {
		case xml.ProcInst:
			if header || seen || dtd || x.Target != "xml" {
				return false
			}
			header = true
		case xml.Directive:
			if dtd || seen || strings.Join(strings.Fields(string(x)), " ") != appleDTD {
				return false
			}
			dtd = true
		case xml.StartElement:
			if depth == 0 {
				if seen || len(x.Attr) != 1 || x.Attr[0].Name != (xml.Name{Local: "version"}) {
					return false
				}
				seen = true
			} else if len(x.Attr) != 0 {
				return false
			}
			depth++
			if depth > 4 || x.Name.Space != "" {
				return false
			}
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && len(bytes.Trim(x, " \t\n\r")) != 0 {
				return false
			}
		}
	}
	var root element
	return seen && xml.Unmarshal(raw, &root) == nil && j.ownsDocument(root)
}
