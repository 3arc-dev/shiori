package app

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/3arc-dev/shiori/internal/domain"
	"golang.org/x/sys/unix"
	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// Display hints only. Never feed these back into matching, review or execution.
type approvalContext struct {
	Justification string   `json:"justification,omitempty"`
	Steps         []string `json:"steps,omitempty"`
	Script        string   `json:"script,omitempty"`
	ScriptSteps   []string `json:"scriptSteps,omitempty"`
	ScriptNote    string   `json:"scriptNote,omitempty"`
}

func addApprovalContext(event domain.Event, shell approvalShell, cwd string, reasons ...string) {
	var c approvalContext
	for _, reason := range reasons {
		reason = strings.TrimSpace(reason)
		if reason != "" && len(reason) <= 2048 && !approvalSecret(reason) {
			c.Justification = reason
			break
		}
	}
	c.Steps, c.Script = describeShell(shell.display)
	if c.Script != "" && cwd != "" {
		c.ScriptNote, c.ScriptSteps = describeScript(cwd, c.Script)
	}
	event["approvalContext"] = c
}

var tailCount = regexp.MustCompile(`^[0-9]{1,6}$`)
var commandName = regexp.MustCompile(`^[a-zA-Z0-9_.+-]{1,64}$`)

// Walk syntax even when dynamic arguments prevent automatic approval. Only
// literal words may identify commands or files. Never run shell expansions.
func describeShell(source string) ([]string, string) {
	file := parseApprovalCommand(source)
	if file == nil {
		return []string{"partial"}, ""
	}
	var steps []string
	var script, status string
	partial, changedDir := false, false
	syntax.Walk(file, func(node syntax.Node) bool {
		if len(steps) >= 8 {
			if node != nil {
				partial = true
			}
			return false
		}
		switch n := node.(type) {
		case *syntax.Redirect:
			switch n.Op {
			case syntax.RdrOut, syntax.RdrAll, syntax.ClbOut:
				steps = append(steps, "redirect")
			case syntax.AppOut, syntax.AppAll:
				steps = append(steps, "append")
			}
		case *syntax.CallExpr:
			if len(n.Args) == 0 {
				if len(n.Assigns) == 1 && n.Assigns[0].Name != nil && n.Assigns[0].Value != nil && shellSource(source, n.Assigns[0].Value) == "$?" {
					status = n.Assigns[0].Name.Value
				} else {
					partial = true
				}
				return true
			}
			var args []string
			for _, w := range n.Args {
				if !staticApprovalWord(w) {
					break
				}
				words, err := expand.Fields(nil, w)
				if err != nil || len(words) != 1 {
					break
				}
				args = append(args, words[0])
			}
			if len(args) == 0 {
				partial = true
				return true
			}
			if args[0] == "exit" && status != "" && len(n.Args) == 2 && shellSource(source, n.Args[1]) == "$"+status {
				steps = append(steps, "exitStatus")
				return true
			}
			if len(args) != len(n.Args) {
				partial = true
			}
			if args[0] == "cd" || args[0] == "pushd" || args[0] == "popd" {
				changedDir = true
			}
			step, path := commandStep(args)
			if step != "" {
				steps = append(steps, step)
			} else {
				partial = true
			}
			if path != "" && script == "" && !changedDir {
				script = path
			}
		}
		return true
	})
	if partial || len(steps) == 0 {
		steps = append(steps, "partial")
	}
	return steps, script
}

func shellSource(src string, w *syntax.Word) string {
	return src[w.Pos().Offset():w.End().Offset()]
}

func commandStep(args []string) (string, string) {
	if args[0] == "mise" && len(args) > 3 && args[1] == "exec" && args[2] == "--" {
		args = args[3:]
	}
	name := filepath.Base(args[0])
	if len(args) > 1 {
		switch name + " " + args[1] {
		case "xcrun xctest":
			return "xctest", ""
		case "go test", "swift test", "npm test", "cargo test":
			return "test", ""
		case "npm install", "npm ci", "bundle install", "pip install":
			return "install", ""
		case "go build", "swift build", "cargo build":
			return "build", ""
		case "git status":
			return "gitStatus", ""
		case "git diff":
			return "gitDiff", ""
		case "git commit":
			return "gitCommit", ""
		case "git push":
			return "gitPush", ""
		}
		if name == "gh" && args[1] == "pr" && len(args) > 2 && args[2] == "create" {
			return "pullRequest", ""
		}
		if name == "tail" {
			count := strings.TrimPrefix(args[1], "-")
			if args[1] == "-n" && len(args) > 2 {
				count = args[2]
			}
			if strings.HasPrefix(args[1], "-") && tailCount.MatchString(count) {
				return "tail:" + count, ""
			}
		}
		switch name {
		case "sh", "bash", "zsh", "python", "python3", "ruby", "node", "perl":
			if !strings.HasPrefix(args[1], "-") {
				return "script", args[1]
			}
		}
	}
	if strings.Contains(args[0], "/") && scriptExtension(args[0]) {
		return "script", args[0]
	}
	switch name {
	case "xctest":
		return "xctest", ""
	case "pytest", "rspec":
		return "test", ""
	case "cat", "head", "tail", "less":
		return "read", ""
	case "rg", "grep", "find", "fd":
		return "search", ""
	case "rm", "rmdir", "unlink":
		return "remove", ""
	case "cp":
		return "copy", ""
	case "mv":
		return "move", ""
	case "curl", "wget", "ssh", "scp":
		return "network", ""
	case "touch", "mkdir", "tee":
		return "write", ""
	}
	if commandName.MatchString(name) {
		return "run:" + name, ""
	}
	return "", ""
}

func scriptExtension(path string) bool {
	return slices.Contains([]string{".sh", ".bash", ".zsh", ".py", ".rb", ".js", ".mjs", ".pl"}, filepath.Ext(path))
}

func describeScript(cwd, path string) (string, []string) {
	if !filepath.IsAbs(cwd) || !scriptExtension(path) {
		return "", nil
	}
	// Temporary helpers outside the checkout must be direct children of a
	// system temporary directory. Never expose their comments or identifiers.
	temporary := false
	if filepath.IsAbs(path) {
		if path != filepath.Clean(path) {
			return "", nil
		}
		rel, err := filepath.Rel(cwd, path)
		if err != nil {
			return "", nil
		}
		if !filepath.IsLocal(rel) && slices.Contains([]string{filepath.Clean(os.TempDir()), "/tmp", "/private/tmp"}, filepath.Dir(path)) {
			temporary = true
			cwd, path = filepath.Dir(path), filepath.Base(path)
		} else {
			path = rel
		}
	}
	if !filepath.IsLocal(path) || strings.Contains("/"+filepath.Clean(path), "/.") {
		return "", nil
	}
	root, err := os.OpenRoot(cwd)
	if err != nil {
		return "", nil
	}
	defer root.Close()
	st, err := root.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxApprovalCommandBytes {
		return "", nil
	}
	if temporary {
		stat, ok := st.Sys().(*syscall.Stat_t)
		if !ok || int(stat.Uid) != os.Geteuid() || stat.Nlink != 1 || st.Mode().Perm()&0022 != 0 {
			return "", nil
		}
	}
	f, err := root.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return "", nil
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(st, opened) {
		return "", nil
	}
	b, err := io.ReadAll(io.LimitReader(f, maxApprovalCommandBytes+1))
	if err != nil || len(b) > maxApprovalCommandBytes || !utf8.Valid(b) || slices.Contains(b, byte(0)) || approvalSecret(string(b)) {
		return "", nil
	}
	src := string(b)
	var steps []string
	switch filepath.Ext(path) {
	case ".sh", ".bash", ".zsh":
		steps, _ = describeShell(src)
	default:
		steps = scriptHints(src)
	}
	if temporary {
		for i, step := range steps {
			if strings.HasPrefix(step, "run:") || strings.HasPrefix(step, "tail:") {
				steps[i] = "partial"
			}
		}
		return "", steps
	}
	note := ""
	for line := range strings.Lines(src) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#!") {
			continue
		}
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			note = strings.TrimSpace(strings.TrimLeft(line, "#/"))
			if len(note) > 240 {
				note = ""
			}
		}
		break
	}
	return note, steps
}

// These are hints about common library calls, not a full language parser.
// Only emit fixed action codes. Do not include arguments or source lines.
var scriptCall = regexp.MustCompile(`\b(read_text|read_bytes|readFile(?:Sync)?|File\.read|write_text|write_bytes|writeFile(?:Sync)?|File\.write|unlink(?:Sync)?|os\.remove|shutil\.rmtree|File\.delete|shutil\.copy2?|shutil\.move|requests\.(?:get|post|put|delete)|urlopen|fetch|subprocess\.(?:run|Popen|check_call|check_output)|system)\s*\(`)

func scriptHints(src string) []string {
	var steps []string
	for line := range strings.Lines(src) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		for _, match := range scriptCall.FindAllStringSubmatch(line, -1) {
			step := "network"
			switch match[1] {
			case "read_text", "read_bytes", "readFile", "readFileSync", "File.read":
				step = "read"
			case "write_text", "write_bytes", "writeFile", "writeFileSync", "File.write":
				step = "write"
			case "unlink", "unlinkSync", "os.remove", "shutil.rmtree", "File.delete":
				step = "remove"
			case "shutil.copy", "shutil.copy2":
				step = "copy"
			case "shutil.move":
				step = "move"
			case "subprocess.run", "subprocess.Popen", "subprocess.check_call", "subprocess.check_output", "system":
				step = "subprocess"
			}
			if !slices.Contains(steps, step) {
				steps = append(steps, step)
			}
		}
	}
	if len(steps) > 0 {
		steps = append(steps, "partial")
	}
	return steps
}
