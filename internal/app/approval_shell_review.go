package app

import (
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

const (
	maxShellDepth         = 8
	invalidShellReason    = "Dynamic arguments, redirection or unsupported shell syntax require manual review."
	transferReason        = "External transfer requires manual approval."
	outsideDeletionReason = "Changes outside the working directory require manual approval."
	recursiveReason       = "Recursive deletion requires manual approval."
)

// Keep scanning after a stop: a later word may require masking the entire event.
func (s *approvalShell) stop(reason string) {
	if s.manualReason == "" {
		s.manualReason = reason
	}
}

// An incomplete scan cannot establish that a command is safe to log.
func (s *approvalShell) incompleteScan() {
	s.incomplete = true
	s.stop(invalidShellReason)
}

// Only pass literal nodes to expand.Literal. The initial empty quote disables
// tilde lookup. Mark unknown values without joining unrelated literal fragments.
const unknownShellValue = "\x01"

func (s *approvalShell) reviewWord(w *syntax.Word) string {
	parts := []syntax.WordPart{&syntax.SglQuoted{}}
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			parts = append(parts, p)
		case *syntax.SglQuoted:
			if p.Dollar {
				// Literal truncates ANSI-C quotes at NUL. Format preserves it,
				// but stops early on a control escape, so mask that case too.
				value, _, err := expand.Format(nil, p.Value, nil)
				if err != nil || strings.ContainsRune(value, 0) || strings.Contains(p.Value, `\c`) {
					s.incompleteScan()
				}
			}
			parts = append(parts, p)
		case *syntax.DblQuoted:
			if p.Dollar {
				s.stop(invalidShellReason)
			}
			for _, quoted := range p.Parts {
				if lit, ok := quoted.(*syntax.Lit); ok {
					parts = append(parts, &syntax.DblQuoted{Parts: []syntax.WordPart{lit}})
				} else {
					parts = append(parts, &syntax.SglQuoted{Value: unknownShellValue})
				}
			}
		default:
			parts = append(parts, &syntax.SglQuoted{Value: unknownShellValue})
		}
	}
	value, err := expand.Literal(nil, &syntax.Word{Parts: parts})
	if err != nil || !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
		s.stop(invalidShellReason)
	}
	return value
}

func (s *approvalShell) inspect(file *syntax.File, source string, depth int, outside bool) {
	s.exclusionCommands = append(s.exclusionCommands, source)
	var timed syntax.Pos
	scopes := make(map[int]bool)
	level := 0
	syntax.Walk(file, func(node syntax.Node) bool {
		if node == nil {
			if saved, ok := scopes[level]; ok {
				outside = saved
				delete(scopes, level)
			}
			level--
			return true
		}
		if level >= 128 {
			s.incompleteScan()
			return false
		}
		level++
		switch n := node.(type) {
		case *syntax.Subshell, *syntax.CmdSubst, *syntax.ProcSubst, *syntax.FuncDecl:
			scopes[level] = outside
		case *syntax.TimeClause:
			if n.Stmt != nil {
				timed = n.Stmt.Pos()
			}
		case *syntax.Word:
			value := s.reviewWord(n)
			for _, part := range strings.Split(value, unknownShellValue) {
				if part != "" {
					s.scanOnly = append(s.scanOnly, part)
				}
			}
		case *syntax.Assign:
			if n.Name != nil && n.Value != nil {
				s.scanOnly = append(s.scanOnly, n.Name.Value+"="+s.reviewWord(n.Value))
			}
		case *syntax.Stmt:
			call, ok := n.Cmd.(*syntax.CallExpr)
			if !ok || len(call.Args) == 0 {
				break
			}
			args := make([]string, len(call.Args))
			for i, word := range call.Args {
				args[i] = s.reviewWord(word)
			}
			if args[0] == "" {
				s.stop(invalidShellReason)
			}
			start, end := call.Pos().Offset(), call.End().Offset()
			if start < end && end <= uint(len(source)) {
				s.scanOnly = append(s.scanOnly, source[start:end])
				s.exclusionCommands = append(s.exclusionCommands, source[start:end])
			}
			command := strings.Join(args, " ")
			s.scanOnly = append(s.scanOnly, command)
			s.exclusionCommands = append(s.exclusionCommands, command)
			if n.Pos() == timed {
				args = append([]string{"time"}, args...)
			}
			s.inspectCall(args, n.Redirs, depth, &outside)
		}
		return true
	})
}

func (s *approvalShell) inspectScript(body string, depth int, outside bool) {
	if depth >= maxShellDepth {
		s.incompleteScan()
		return
	}
	file := parseApprovalCommand(body)
	if file == nil {
		s.stop(invalidShellReason)
		return
	}
	s.scanOnly = append(s.scanOnly, body)
	s.inspect(file, body, depth+1, outside)
}

// Skip options only in a known wrapper's command position. Unknown options
// are left to the reviewer. Never search arbitrary operands for command names.
func skipShellOptions(args []string, takesValue ...string) []string {
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		flag := args[0]
		args = args[1:]
		if flag == "--" {
			break
		}
		if len(args) > 0 && slices.Contains(takesValue, flag) {
			args = args[1:]
		}
	}
	return args
}

func outsideShellPath(path string) bool {
	return path != "" && (!filepath.IsLocal(path) || strings.HasPrefix(path, "~") || strings.Contains(path, unknownShellValue))
}

// Directory flags apply only to the wrapped invocation. Script options must
// be inspected before skipping the remaining arguments.
func (s *approvalShell) wrapperOptions(name string, args []string, depth int, outside *bool) []string {
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		arg := args[0]
		args = args[1:]
		if arg == "--" {
			break
		}
		flag, value, inline := strings.Cut(arg, "=")
		if len(flag) > 2 && (flag[:2] == "-C" || name == "env" && flag[:2] == "-S" || name == "mise" && flag[:2] == "-c") {
			flag, value, inline = arg[:2], arg[2:], true
		}
		switch flag {
		case "-C", "--cd", "--chdir", "--work-tree", "-c", "--command", "-S", "--split-string",
			"-E", "--env", "-u", "--unset", "--git-dir", "--namespace", "--super-prefix", "--config-env", "--attr-source":
			if !inline && len(args) > 0 {
				value, args = args[0], args[1:]
			}
		default:
			continue
		}
		switch flag {
		case "-C", "--cd", "--chdir", "--work-tree":
			*outside = *outside || outsideShellPath(value)
		case "-S", "--split-string":
			if name == "env" {
				// env appends the remaining argv to the split command.
				if len(args) > 0 {
					value = normalizeApprovalCall(value, args)
					if value == "" {
						s.incompleteScan()
						return nil
					}
				}
				s.inspectScript(value, depth, *outside)
				return nil
			}
		case "-c", "--command":
			if name == "mise" {
				s.inspectScript(value, depth, *outside)
				return nil
			}
		}
	}
	return args
}

func (s *approvalShell) inspectCall(args []string, redirs []*syntax.Redirect, depth int, cwd *bool) {
	outside := *cwd
	for len(args) > 0 {
		name := filepath.Base(args[0])
		args = args[1:]
		switch name {
		case "cd", "chdir", "pushd", "popd":
			// Only a single relative operand establishes a local target.
			// zsh also accepts stack indices and two-operand path substitution.
			if name == "popd" || len(args) != 1 || args[0] == "" || strings.HasPrefix(args[0], "-") || strings.HasPrefix(args[0], "+") || outsideShellPath(args[0]) {
				*cwd = true
			}
		case "su", "sudoedit":
			s.stop("Privilege changes and nested execution need manual review.")
		case "sudo", "doas", "runuser", "pkexec":
			s.stop("Privilege changes and nested execution need manual review.")
			args = skipShellOptions(args, "-u", "-g", "--user", "--group", "-p", "--prompt", "-h", "--host", "-C", "-D", "--chdir")
			continue
		case "push", "publish", "upload", "scp", "rsync", "curl", "wget", "sftp", "ftp", "ssh":
			s.stop(transferReason)
		case "git":
			args = s.wrapperOptions(name, args, depth, &outside)
			if outside && len(args) > 0 && args[0] == "rm" {
				s.stop(outsideDeletionReason)
			}
			s.inspectGit(args)
		case "gh":
			rest := skipShellOptions(args, "-R", "--repo")
			if len(rest) > 0 {
				actions := skipShellOptions(rest[1:], "-R", "--repo")
				if rest[0] == "api" || len(actions) > 0 && slices.Contains([]string{"create", "merge", "edit", "delete", "upload", "publish", "comment", "close", "review", "push", "deploy", "run"}, actions[0]) {
					s.stop("GitHub changes and API requests require manual approval.")
				}
			}
		case "aws", "gcloud", "gsutil":
			rest := skipShellOptions(args, "--profile", "--region", "--project", "--endpoint-url")
			if len(rest) > 0 && (rest[0] == "s3" || rest[0] == "s3api" || rest[0] == "storage") {
				rest = rest[1:]
			}
			if len(rest) > 0 && slices.Contains([]string{"cp", "mv", "sync", "rsync", "put-object", "upload-part", "rm"}, rest[0]) {
				s.stop(transferReason)
			}
		case "python", "python3":
			if len(args) >= 2 && args[0] == "-m" && args[1] == "twine" {
				args = args[1:]
				continue
			}
		case "npm", "pnpm", "yarn", "cargo", "gem", "docker", "podman", "twine", "uv", "poetry":
			rest := skipShellOptions(args, "--prefix", "--registry", "--cwd", "-C")
			if (name == "docker" || name == "podman") && len(rest) > 0 && rest[0] == "image" {
				rest = rest[1:]
			}
			if len(rest) > 0 && slices.Contains([]string{"publish", "push", "upload"}, rest[0]) {
				s.stop(transferReason)
			}
		case "launchctl":
			if len(args) > 0 && (args[0] == "bootstrap" || args[0] == "load") {
				s.stop("Registering automatic execution requires manual approval.")
			}
		case "shred", "mkfs":
			s.stop("Destructive operations require manual approval.")
		case "rm", "rmdir", "unlink":
			options := true
			for _, arg := range args {
				if options && strings.HasPrefix(arg, "-") {
					if arg == "--" {
						options = false
					} else if longOptionMatches(arg, "--recursive") || !strings.HasPrefix(arg, "--") && strings.ContainsAny(arg, "rR") {
						s.stop(recursiveReason)
					}
					continue
				}
				if outside || outsideShellPath(arg) || filepath.Clean(arg) == "." {
					s.stop(outsideDeletionReason)
				}
			}
		case "find":
			for _, root := range skipShellOptions(args) {
				if strings.HasPrefix(root, "-") || root == "(" || root == "!" {
					break
				}
				outside = outside || outsideShellPath(root)
			}
			for len(args) > 0 {
				arg := args[0]
				args = args[1:]
				switch arg {
				case "-delete":
					s.stop(recursiveReason)
				case "-exec", "-execdir", "-ok", "-okdir":
					if depth >= maxShellDepth {
						s.incompleteScan()
						return
					}
					end := 0
					for end < len(args) && args[end] != ";" && args[end] != "+" {
						end++
					}
					s.inspectCall(args[:end], nil, depth+1, &outside)
					args = args[end:]
				}
			}
		case "eval":
			if len(args) > 0 && args[0] == "--" {
				args = args[1:]
			}
			s.inspectScript(strings.Join(args, " "), depth, outside)
		case "sh", "bash", "zsh", "dash", "ksh":
			for len(args) > 0 && (strings.HasPrefix(args[0], "-") || strings.HasPrefix(args[0], "+")) {
				flag := args[0]
				args = args[1:]
				if flag == "--" {
					break
				}
				if flag[0] == '-' && !strings.HasPrefix(flag, "--") && strings.Contains(flag, "c") {
					if len(args) == 0 {
						s.stop(invalidShellReason)
					} else {
						s.inspectScript(args[0], depth, outside)
					}
					return
				}
				if len(args) > 0 && slices.Contains([]string{"-o", "-O", "+o", "+O", "--rcfile", "--init-file"}, flag) {
					args = args[1:]
				}
			}
			for _, redir := range redirs {
				if redir.Hdoc != nil {
					body := redir.Hdoc.Lit()
					if body == "" {
						body = s.reviewWord(redir.Hdoc)
					}
					s.inspectScript(body, depth, outside)
				} else if redir.Op == syntax.WordHdoc {
					s.inspectScript(s.reviewWord(redir.Word), depth, outside)
				}
			}
		case "env":
			args = s.wrapperOptions(name, args, depth, &outside)
			for len(args) > 0 && strings.Contains(args[0], "=") {
				args = args[1:]
			}
			continue
		case "mise", "bundle", "bundler":
			args = s.wrapperOptions(name, args, depth, &outside)
			if name != "mise" && len(args) > 0 && strings.HasPrefix(args[0], "_") {
				args = args[1:]
			}
			if len(args) == 0 || !slices.Contains([]string{"x", "exec", "e", "ex", "exe"}, args[0]) {
				return
			}
			args = args[1:]
			if i := slices.Index(args, "--"); name == "mise" && i >= 0 {
				s.wrapperOptions(name, args[:i], depth, &outside)
				args = args[i+1:]
			} else {
				args = s.wrapperOptions(name, args, depth, &outside)
			}
			continue
		case "timeout", "gtimeout":
			args = skipShellOptions(args, "-s", "-k", "--kill-after", "--signal")
			if len(args) > 0 {
				args = args[1:] // duration
			}
			continue
		case "xargs":
			args = skipShellOptions(args, "-a", "-n", "-P", "-I", "-L", "-s", "-d", "-E", "-R", "-J", "-S")
			continue
		case "command":
			if len(args) > 0 && (args[0] == "-v" || args[0] == "-V") {
				return
			}
			args = skipShellOptions(args)
			continue
		case "time":
			args = skipShellOptions(args, "-o", "-f", "--output", "--format")
			continue
		case "rtk", "builtin", "exec", "nohup", "nice", "noglob", "nocorrect":
			args = skipShellOptions(args, "-a", "-n", "--adjustment")
			if name == "rtk" && len(args) > 0 && args[0] == "proxy" {
				args = args[1:]
			}
			continue
		default:
			if command, ok := strings.CutPrefix(name, "git-"); ok {
				s.inspectGit(append([]string{command}, args...))
			}
		}
		return
	}
}

// Review Git changes in context, including wrapped and dashed invocations.
// Keep them out of static matching even when a rule matches the entire shell.
func (s *approvalShell) inspectGit(args []string) {
	if staticGitArgs(args) {
		return
	}
	s.sessionOnly = true
	switch args[0] {
	case "send-email":
		s.stop(transferReason)
	case "worktree":
		if len(args) > 1 && args[1] == "remove" {
			s.stop("Changing worktrees requires manual approval.")
		}
	case "rm":
		s.stop("This Git operation requires manual approval.")
	}
}
