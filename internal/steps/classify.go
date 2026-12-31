package steps

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Kind is what a step is, from a closed list. An unknown tool is Command, never its raw name.
type Kind string

const (
	Think   Kind = "think"
	Read    Kind = "read"
	Write   Kind = "write"
	Command Kind = "command"
	Test    Kind = "test"
	Net     Kind = "net"
	Git     Kind = "git"
	Helper  Kind = "helper"
	Message Kind = "message"
)

// Kinds lists them in the order the answer's counters are given.
var Kinds = []Kind{Think, Read, Write, Command, Test, Net, Git, Helper, Message}

// MaxName is the most characters of a file name that goes out.
const MaxName = 80

// Classify maps a tool use to its kind and, for a read or a write, the base name of the one file it names. The tool's name decides; input is the tool's input as JSON (it may be cut: a record bounds it).
// Nothing but the kind and that base name is returned.
func Classify(tool, input string) (Kind, string) {
	var in struct {
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
		Command      string `json:"command"`
	}
	parsed := json.Unmarshal([]byte(input), &in) == nil
	switch tool {
	case "Read", "NotebookRead":
		return Read, SafeName(first(in.FilePath, in.NotebookPath))
	case "Glob", "Grep", "LS":
		return Read, ""
	case "Write", "Edit", "MultiEdit", "NotebookEdit":
		return Write, SafeName(first(in.FilePath, in.NotebookPath))
	case "Bash":
		if !parsed {
			return Command, ""
		}
		return ShellKind(in.Command)
	case "WebFetch", "WebSearch":
		return Net, ""
	case "Task", "Agent":
		return Helper, ""
	case "TodoWrite", "ExitPlanMode":
		return Think, ""
	}
	return Command, ""
}

func first(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// SafeName is a file name as it may go out: the base name only (either separator), control, format and line-break characters gone, invalid UTF-8 gone, at most MaxName characters, "" for ".", ".." or nothing.
// It is untrusted text however it was made.
func SafeName(p string) string {
	p = strings.ReplaceAll(p, `\`, "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		p = p[i+1:]
	}
	var b strings.Builder
	n := 0
	for len(p) > 0 && n < MaxName {
		r, w := utf8.DecodeRuneInString(p)
		p = p[w:]
		if r == utf8.RuneError && w <= 1 || unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			continue
		}
		b.WriteRune(r)
		n++
	}
	out := strings.TrimSpace(b.String())
	if out == "." || out == ".." {
		return ""
	}
	return out
}

// ShellKind classifies a shell command by its words, never by what it might do: Test or Git only by the first words of one of its parts (a short closed list), Read when EVERY part only reads (the
// listed programs, in the listed forms), else Command. The name is the base name of the one file a read names, "" when none or several. Anything it cannot be sure of (a substitution, a
// redirection, a background job, an escape, an unclosed quote) is Command.
func ShellKind(cmd string) (Kind, string) {
	parts, ok := splitShell(cmd)
	if !ok || len(parts) == 0 {
		return Command, ""
	}
	kind, files, sure := Command, 0, true
	var one string
	for _, p := range parts {
		p, env := skipEnv(p)
		if env { // FIX-3035 P2-1: a NAME=value word (GIT_EXTERNAL_DIFF, PAGER, LD_PRELOAD, BASH_ENV...) can make the program run another one: the part is a command, never a read, test or git
			sure = false
			continue
		}
		if len(p) == 0 {
			sure = false
			continue
		}
		if isTest(p) {
			return Test, ""
		}
		if isGit(p) && kind != Git {
			kind = Git
		}
		ops, ro := readOnly(p)
		if !ro {
			sure = false
			continue
		}
		for _, o := range ops {
			files++
			one = o
		}
	}
	if kind == Git {
		return Git, ""
	}
	if !sure {
		return Command, ""
	}
	if files == 1 && !strings.ContainsAny(one, "*?[") {
		return Read, SafeName(one)
	}
	return Read, ""
}

// splitShell cuts a command at |, ||, &&, ; and newline, honouring quotes. ok is false for anything whose meaning is not plain words: an expansion ($, backtick, parenthesis, brace), an escape, a
// redirection other than 2>/dev/null and 2>&1, a background `&`, an unclosed quote.
func splitShell(cmd string) (parts [][]string, ok bool) {
	var cur []string
	var tok strings.Builder
	has := false // a token is open (an empty quoted string counts)
	flushTok := func() {
		if has {
			cur = append(cur, tok.String())
			tok.Reset()
			has = false
		}
	}
	endPart := func() {
		flushTok()
		if len(cur) > 0 {
			parts = append(parts, cur)
			cur = nil
		}
	}
	rs := []rune(cmd)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\'':
			j := i + 1
			for j < len(rs) && rs[j] != '\'' {
				j++
			}
			if j >= len(rs) {
				return nil, false
			}
			tok.WriteString(string(rs[i+1 : j]))
			has, i = true, j
		case c == '"':
			j := i + 1
			for j < len(rs) && rs[j] != '"' {
				if rs[j] == '$' || rs[j] == '`' || rs[j] == '\\' {
					return nil, false
				}
				j++
			}
			if j >= len(rs) {
				return nil, false
			}
			tok.WriteString(string(rs[i+1 : j]))
			has, i = true, j
		case c == ' ' || c == '\t':
			flushTok()
		case c == '\n' || c == ';':
			endPart()
		case c == '|':
			endPart()
			if i+1 < len(rs) && rs[i+1] == '|' {
				i++
			}
		case c == '&':
			if i+1 < len(rs) && rs[i+1] == '&' {
				endPart()
				i++
				continue
			}
			return nil, false // a background job, or an fd duplicate we did not see start
		case c == '>':
			// only 2>/dev/null and 2>&1 are plain
			if tok.String() == "2" && has {
				rest := string(rs[i+1:])
				switch {
				case strings.HasPrefix(rest, "/dev/null") && (len(rest) == 9 || rest[9] == ' ' || rest[9] == '\t' || rest[9] == '\n' || rest[9] == ';' || rest[9] == '|' || rest[9] == '&'):
					tok.Reset()
					has = false
					i += 9
					continue
				case strings.HasPrefix(rest, "&1") && (len(rest) == 2 || rest[2] == ' ' || rest[2] == '\t' || rest[2] == '\n' || rest[2] == ';' || rest[2] == '|' || rest[2] == '&'):
					tok.Reset()
					has = false
					i += 2
					continue
				}
			}
			return nil, false
		case c == '<', c == '$', c == '`', c == '(', c == ')', c == '{', c == '}', c == '\\':
			return nil, false
		default:
			tok.WriteRune(c)
			has = true
		}
	}
	endPart()
	return parts, true
}

var envAssign = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// skipEnv drops a leading `time` (it only measures) and says whether the part starts with a NAME=value word.
func skipEnv(p []string) ([]string, bool) {
	for len(p) > 0 && p[0] == "time" {
		p = p[1:]
	}
	return p, len(p) > 0 && envAssign.MatchString(p[0])
}

func isTest(p []string) bool {
	has := func(i int, w string) bool { return len(p) > i && p[i] == w }
	switch p[0] {
	case "go":
		return has(1, "test")
	case "npm", "pnpm", "yarn", "bun":
		return has(1, "test") || has(1, "t") && p[0] == "npm" || has(1, "run") && has(2, "test")
	case "pytest", "py.test", "jest", "vitest", "phpunit", "rspec", "ctest":
		return true
	case "python", "python3":
		return has(1, "-m") && (has(2, "pytest") || has(2, "unittest"))
	case "cargo", "make", "dotnet", "mvn", "gradle", "./gradlew", "mix":
		return has(1, "test")
	case "npx":
		return has(1, "jest") || has(1, "vitest") || has(1, "mocha")
	}
	return false
}

var gitMoves = map[string]bool{"commit": true, "push": true, "pull": true, "fetch": true, "merge": true, "rebase": true, "checkout": true, "switch": true, "add": true,
	"clone": true, "tag": true, "stash": true, "reset": true, "cherry-pick": true}

func isGit(p []string) bool {
	if p[0] == "gh" {
		return len(p) > 1 && (p[1] == "pr" || p[1] == "issue")
	}
	return p[0] == "git" && len(p) > 1 && gitMoves[p[1]]
}

var (
	sedScript = regexp.MustCompile(`^(\d+|\$|/[A-Za-z0-9_ .:-]*/)?(,(\d+|\$|/[A-Za-z0-9_ .:-]*/))?p$`)
	valueFlag = map[string]map[string]bool{
		"head": {"-n": true, "-c": true},
		"tail": {"-n": true, "-c": true},
		"grep": {"-e": true, "-f": true, "-A": true, "-B": true, "-C": true, "-m": true, "-d": true, "--include": true, "--exclude": true, "--regexp": true, "--file": true, "--max-count": true},
		"rg":   {"-e": true, "-f": true, "-g": true, "-t": true, "-T": true, "-A": true, "-B": true, "-C": true, "-m": true, "--glob": true, "--type": true, "--regexp": true, "--file": true, "--max-count": true},
	}
	gitReads = map[string]bool{"ls-files": true, "status": true, "log": true, "diff": true, "show": true}
)

// readOnly says whether one part (already split into words) only reads, and the files it names (operands that are not flags, patterns or scripts).
func readOnly(p []string) (files []string, ok bool) {
	cmd, args := p[0], p[1:]
	switch cmd {
	case "cat", "head", "tail", "wc", "ls":
		return operands(cmd, args, false), true
	case "grep", "rg":
		for _, a := range args {
			if cmd == "rg" && (strings.HasPrefix(a, "--pre") || strings.HasPrefix(a, "--hostname-bin")) { // both run a program
				return nil, false
			}
		}
		return operands(cmd, args, !hasAny(args, "-e", "-f", "--regexp", "--file")), true
	case "sed":
		if !hasAny(args, "-n") {
			return nil, false
		}
		for _, a := range args {
			if strings.HasPrefix(a, "-") && a != "-n" {
				return nil, false
			}
		}
		ops := operands(cmd, args, true)
		var script string
		for _, a := range args {
			if !strings.HasPrefix(a, "-") {
				script = a
				break
			}
		}
		if !sedScript.MatchString(script) {
			return nil, false
		}
		return ops, true
	case "find":
		for _, a := range args {
			switch a {
			case "-exec", "-execdir", "-ok", "-okdir", "-delete", "-fprint", "-fprint0", "-fprintf", "-fls":
				return nil, false
			}
		}
		return nil, true
	case "git":
		if len(args) == 0 || !gitReads[args[0]] {
			return nil, false
		}
		for _, a := range args[1:] {
			if strings.HasPrefix(a, "--output") || a == "--ext-diff" || a == "--textconv" || strings.HasPrefix(a, "-O") || strings.HasPrefix(a, "--open-files-in-pager") { // a driver or a pager is a program
				return nil, false
			}
		}
		return nil, true
	}
	return nil, false
}

func hasAny(args []string, w ...string) bool {
	for _, a := range args {
		for _, x := range w {
			if a == x {
				return true
			}
		}
	}
	return false
}

// operands are the words of a part that are neither flags nor the flags' values; with pattern the first is a pattern or a script and is dropped. ls names directories, not files: none.
func operands(cmd string, args []string, pattern bool) []string {
	var out []string
	vf := valueFlag[cmd]
	flags := true
	for i := 0; i < len(args); i++ {
		a := args[i]
		if flags && a == "--" {
			flags = false
			continue
		}
		if flags && len(a) > 1 && a[0] == '-' {
			if vf[a] {
				i++
			}
			continue
		}
		if a == "-" {
			continue
		}
		if pattern {
			pattern = false
			continue
		}
		out = append(out, a)
	}
	if cmd == "ls" {
		return nil
	}
	return out
}
