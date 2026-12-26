// Package toolinstall is the first-open installer of ADR-038 A11 (task #1920, D124/D125): it reads the version files of a seeded repository as untrusted data, and when the image
// does not have a version a repository names, fetches the vendor's own build of it, checks the hash the vendor publishes, and unpacks it into the workspace's kept directory
// (CIRAK_TOOLS_DIR). It runs inside the container, through its egress proxy, never on the host. It has no hook, no plugin, no environment from a repository and no shell: a version
// string is matched against a closed pattern and used only as part of a path and of a vendor URL.
package toolinstall

import (
	"encoding/json"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
)

// Want is one toolchain version a repository names: Tool is go, node, java or python; Version is the normalised number ("1.25.3", "22", "21"); Source is the file it came from.
type Want struct{ Tool, Version, Source string }

// Note is something Detect saw and did not use, in one sentence (a file it did not understand, a link, two files that disagree).
type Note struct {
	Source string `json:"source"`
	Why    string `json:"why"`
}

// MaxFile is the largest version file Detect reads.
const MaxFile = 64 << 10

var (
	versionShape = regexp.MustCompile(`^[0-9]{1,3}(\.[0-9]{1,3}){0,3}$`)
	vendorPrefix = regexp.MustCompile(`^[a-z][a-z0-9]*-`)
	vendorSuffix = regexp.MustCompile(`-[a-z]{2,10}$`)
	pomVersion   = regexp.MustCompile(`<(maven\.compiler\.release|java\.version|maven\.compiler\.source)>\s*([0-9][0-9.]*)\s*</`)
	gradleJava   = regexp.MustCompile(`JavaLanguageVersion\.of\(\s*([0-9]{1,3})\s*\)`)
)

// files are read in this order; the first file that names a tool wins.
var files = []string{".tool-versions", ".nvmrc", ".node-version", ".java-version", ".sdkmanrc", ".python-version", "go.mod", "package.json", "pom.xml", "build.gradle.kts", "build.gradle"}

type detector struct {
	root  *os.Root
	wants []Want
	notes []Note
}

// Detect reads the version files of the repository directory. It follows no link, reads no file over MaxFile and runs nothing; whatever it does not understand is a Note.
func Detect(repo string) ([]Want, []Note) {
	r, err := os.OpenRoot(repo)
	if err != nil {
		return nil, []Note{{"", "the repository directory cannot be read"}}
	}
	defer r.Close()
	d := &detector{root: r}
	for _, name := range files {
		body, ok := d.read(name)
		if !ok {
			continue
		}
		switch name {
		case ".tool-versions":
			d.toolVersions(name, body)
		case ".nvmrc", ".node-version":
			d.add("node", name, strings.TrimSpace(firstLine(body)))
		case ".java-version":
			d.add("java", name, strings.TrimSpace(firstLine(body)))
		case ".sdkmanrc":
			d.sdkman(name, body)
		case ".python-version":
			d.add("python", name, strings.TrimSpace(firstLine(body)))
		case "go.mod":
			d.goMod(name, body)
		case "package.json":
			d.packageJSON(name, body)
		case "pom.xml":
			if m := pomVersion.FindStringSubmatch(body); m != nil {
				d.add("java", name, m[2])
			}
		default: // the two Gradle files
			if m := gradleJava.FindStringSubmatch(body); m != nil {
				d.add("java", name, m[1])
			}
		}
	}
	sort.SliceStable(d.wants, func(i, j int) bool { return d.wants[i].Tool < d.wants[j].Tool })
	return d.wants, d.notes
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// read returns the file's text when it is a regular file of at most MaxFile bytes; a link, a directory, a big file is a note and no text, an absent file nothing.
func (d *detector) read(name string) (string, bool) {
	fi, err := d.root.Lstat(name)
	if err != nil {
		return "", false
	}
	if !fi.Mode().IsRegular() {
		d.notes = append(d.notes, Note{name, name + " is not a regular file: not read"})
		return "", false
	}
	if fi.Size() > MaxFile {
		d.notes = append(d.notes, Note{name, name + " is over 64 KiB: not read"})
		return "", false
	}
	f, err := d.root.Open(name)
	if err != nil {
		return "", false
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxFile+1))
	if err != nil || len(b) > MaxFile {
		return "", false
	}
	return string(b), true
}

// normalise turns what a file says into a plain number, or "" when it is not one (a range, an alias, a pre-release, anything with a character outside the closed pattern).
func normalise(tool, raw string) string {
	v := strings.TrimSpace(raw)
	if tool == "java" {
		v = vendorSuffix.ReplaceAllString(vendorPrefix.ReplaceAllString(v, ""), "")
	}
	v = strings.TrimLeft(v, "^~>=v ")
	if !versionShape.MatchString(v) {
		return ""
	}
	if tool == "java" && strings.HasPrefix(v, "1.") { // 1.8 is Java 8
		if rest := strings.TrimPrefix(v, "1."); rest != "" {
			v = strings.SplitN(rest, ".", 2)[0]
		}
	}
	return v
}

func (d *detector) add(tool, source, raw string) {
	v := normalise(tool, raw)
	if v == "" {
		d.notes = append(d.notes, Note{source, source + " names \"" + clip(raw) + "\", which is not one version number: not used"})
		return
	}
	for _, w := range d.wants {
		if w.Tool == tool {
			if w.Version != v {
				d.notes = append(d.notes, Note{source, source + " names " + tool + " " + v + " but " + w.Source + " names " + w.Version + ": using " + w.Source})
			}
			return
		}
	}
	d.wants = append(d.wants, Want{tool, v, source})
}

func clip(s string) string {
	if len(s) > 40 {
		return s[:40] + "..."
	}
	return s
}

var toolNames = map[string]string{"nodejs": "node", "node": "node", "java": "java", "python": "python", "golang": "go", "go": "go"}

func (d *detector) toolVersions(source, body string) {
	for _, line := range strings.Split(body, "\n") {
		line, _, _ = strings.Cut(line, "#")
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		if tool, ok := toolNames[f[0]]; ok {
			d.add(tool, source, f[1])
		}
	}
}

func (d *detector) sdkman(source, body string) {
	for _, line := range strings.Split(body, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "java="); ok {
			d.add("java", source, v)
			return
		}
	}
}

func (d *detector) goMod(source, body string) {
	goLine := ""
	for _, line := range strings.Split(body, "\n") {
		line, _, _ = strings.Cut(line, "//")
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "toolchain" && f[1] != "default" {
			d.add("go", source, strings.TrimPrefix(f[1], "go"))
			return
		}
		if len(f) == 2 && f[0] == "go" && goLine == "" {
			goLine = f[1]
		}
	}
	if goLine != "" {
		d.add("go", source, goLine)
	}
}

func (d *detector) packageJSON(source, body string) {
	var p struct {
		Engines    struct{ Node string }
		DevEngines struct{ Runtime json.RawMessage }
	}
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		d.notes = append(d.notes, Note{source, source + " is not valid JSON: not used"})
		return
	}
	var one struct{ Name, Version string }
	var many []struct{ Name, Version string }
	if json.Unmarshal(p.DevEngines.Runtime, &one) == nil && one.Name == "node" && one.Version != "" {
		d.add("node", source, one.Version)
		return
	}
	if json.Unmarshal(p.DevEngines.Runtime, &many) == nil {
		for _, m := range many {
			if m.Name == "node" && m.Version != "" {
				d.add("node", source, m.Version)
				return
			}
		}
	}
	if p.Engines.Node != "" {
		d.add("node", source, p.Engines.Node)
	}
}
