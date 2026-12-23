package app

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// Preserve the submitted command for the provider, review and audit. Only
// the allowlist and its suggestions use the normalized spelling.
type approvalShell struct {
	raw, display      string
	calls             []approvalShellCall
	scanOnly          []string
	exclusionCommands []string
	incomplete        bool
	valid             bool
	sessionOnly       bool
	manualReason      string
}

type approvalShellCall struct {
	raw, normalized string
	argv            []string
}

func parseApprovalShell(command string) approvalShell {
	s := approvalShell{raw: command, display: command, scanOnly: []string{command}}
	file := parseApprovalCommand(command)
	if file == nil {
		s.manualReason = invalidShellReason
		return s
	}
	s.inspect(file, command, 0, false)
	s.valid = s.walk(file, command, 0) && len(s.calls) > 0
	if s.manualReason != "" {
		s.sessionOnly = true
	}
	return s
}

func (s *approvalShell) walk(file *syntax.File, source string, depth int) bool {
	ok := len(file.Last) == 0
	for _, stmt := range file.Stmts {
		if !s.collect(source, stmt, depth, depth == 0 && len(file.Stmts) == 1 && !stmt.Semicolon.IsValid()) {
			ok = false
		}
	}
	return ok
}

func approvalStderrMerge(source string, redir *syntax.Redirect) bool {
	start, end := redir.Pos().Offset(), redir.End().Offset()
	return redir.Op == syntax.DplOut && redir.N != nil && redir.N.Value == "2" && redir.Word.Lit() == "1" &&
		start < end && end <= uint(len(source)) && source[start:end] == "2>&1"
}

// Check source spelling too: the AST can elide line continuations.
func approvalRedirects(source string, stmt *syntax.Stmt) bool {
	redirs := stmt.Redirs
	first := redirs[0]
	if len(redirs) == 1 && approvalStderrMerge(source, first) {
		return true
	}
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || len(call.Args) == 0 || len(redirs) > 2 || first.Op != syntax.RdrOut || first.Word.Lit() != "/dev/null" {
		return false
	}
	start, end := first.Pos().Offset(), first.End().Offset()
	if call.End().Offset() > start || start >= end || end > uint(len(source)) {
		return false
	}
	fd := ""
	if first.N != nil {
		fd = first.N.Value
		if fd != "1" && fd != "2" {
			return false
		}
	}
	target, ok := strings.CutPrefix(source[start:end], fd+">")
	if !ok || strings.TrimLeft(target, " \t") != "/dev/null" {
		return false
	}
	if len(redirs) == 1 {
		return true
	}
	second := redirs[1]
	next := second.Pos().Offset()
	return fd != "2" && approvalStderrMerge(source, second) && end < next && strings.Trim(source[end:next], " \t") == ""
}

func (s *approvalShell) collect(source string, stmt *syntax.Stmt, depth int, outer bool) bool {
	// An unsupported statement can still contain a credential in a literal argument.
	plain := len(stmt.Comments) == 0 && !stmt.Background && !stmt.Coprocess && !stmt.Negated
	if len(stmt.Redirs) > 0 {
		s.sessionOnly = true
		plain = plain && approvalRedirects(source, stmt)
	}
	switch cmd := stmt.Cmd.(type) {
	case *syntax.BinaryCmd:
		switch cmd.Op {
		case syntax.Pipe, syntax.PipeAll, syntax.AndStmt, syntax.OrStmt:
			if cmd.Op == syntax.PipeAll {
				s.sessionOnly = true
				_, x := cmd.X.Cmd.(*syntax.CallExpr)
				_, y := cmd.Y.Cmd.(*syntax.CallExpr)
				plain = plain && x && y && len(cmd.X.Redirs) == 0 && len(cmd.Y.Redirs) == 0
			} else if cmd.Op == syntax.Pipe {
				// Pipelines associate to the left. Keep |& to a single pair.
				producer := cmd.X
				if prev, ok := cmd.X.Cmd.(*syntax.BinaryCmd); ok {
					plain = plain && prev.Op != syntax.PipeAll
					producer = prev.Y
				}
				// With zsh MULTIOS, stdout still reaches the pipe despite >/dev/null.
				if len(producer.Redirs) > 0 {
					first := producer.Redirs[0]
					if first.Op == syntax.RdrOut && (first.N == nil || first.N.Value == "1") {
						plain = false
					}
				}
			}
			// Visit both sides for secret detection even if one requires review.
			left := s.collect(source, cmd.X, depth, false)
			right := s.collect(source, cmd.Y, depth, false)
			return plain && left && right
		}
	case *syntax.CallExpr:
		if !staticApprovalCall(cmd) {
			return false
		}
		start, firstEnd, end := cmd.Pos().Offset(), cmd.Args[0].End().Offset(), cmd.End().Offset()
		if start >= firstEnd || firstEnd > end || end > uint(len(source)) {
			return false
		}
		argv, err := expand.Fields(nil, cmd.Args...)
		if err != nil || len(argv) != len(cmd.Args) || argv[0] == "" {
			return false
		}
		if len(argv) == 3 && isApprovalShell(argv[0]) && (argv[1] == "-c" || argv[1] == "-lc") {
			// Unwrapping would hide a discard on the wrapper itself.
			if len(stmt.Redirs) > 0 && stmt.Redirs[0].Op == syntax.RdrOut {
				plain = false
			}
			if plain && outer {
				s.display = argv[2]
			}
			if depth >= maxShellDepth {
				return false
			}
			inner := parseApprovalCommand(argv[2])
			return inner != nil && s.walk(inner, argv[2], depth+1) && plain
		}
		if !staticApprovalArgs(argv) || sensitiveApproval.MatchString(strings.Join(argv, " ")) {
			s.sessionOnly = true
		}
		normalized := normalizeApprovalCall(source[start:firstEnd], argv[1:])
		s.calls = append(s.calls, approvalShellCall{raw: source[start:end], normalized: normalized, argv: argv})
		return plain && normalized != ""
	}
	return false
}

func isApprovalShell(name string) bool {
	switch name {
	case "bash", "sh", "zsh", "/bin/sh", "/bin/bash", "/bin/zsh", "/usr/bin/sh", "/usr/bin/bash", "/usr/bin/zsh":
		return true
	}
	return false
}

var plainApprovalArgument = regexp.MustCompile(`^[a-zA-Z0-9@_+.,:/%-][a-zA-Z0-9@_+.,:/%=-]*$`)

// Command-name quoting can suppress alias expansion. Only normalize arguments.
// The result must be one line and parse as the same argument list.
func normalizeApprovalCall(name string, args []string) string {
	var b strings.Builder
	b.WriteString(name)
	for _, arg := range args {
		b.WriteByte(' ')
		if plainApprovalArgument.MatchString(arg) && !strings.Contains(arg, "==") {
			b.WriteString(arg)
		} else {
			b.WriteByte('\'')
			b.WriteString(strings.ReplaceAll(arg, "'", `'\''`))
			b.WriteByte('\'')
		}
	}
	if b.Len() > maxApprovalCommandBytes || strings.ContainsAny(b.String(), "\r\n") {
		return ""
	}
	return b.String()
}

func (s approvalShell) candidates() []string {
	if !s.valid || s.sessionOnly {
		return nil
	}
	var parts []string
	for _, call := range s.calls {
		if !slices.Contains(parts, call.normalized) {
			parts = append(parts, call.normalized)
		}
	}
	return parts
}

func (s approvalShell) operations() []string {
	parts := s.candidates()
	for i := range parts {
		parts[i] = "shell " + parts[i]
	}
	return parts
}

const maxApprovalCommandBytes = 16 * 1024

func parseApprovalCommand(command string) *syntax.File {
	if len(command) > maxApprovalCommandBytes || !utf8.ValidString(command) || strings.ContainsAny(command, "\x00\r") {
		return nil
	}
	parser := syntax.NewParser(syntax.KeepComments(true))
	file, err := parser.Parse(strings.NewReader(command), "")
	if err != nil || len(file.Stmts) == 0 {
		return nil
	}
	return file
}

func staticApprovalCall(call *syntax.CallExpr) bool {
	if len(call.Args) == 0 || len(call.Assigns) != 0 {
		return false
	}
	// These zsh reserved words can precede a command but parse as ordinary words.
	switch call.Args[0].Lit() {
	case "foreach", "repeat", "nocorrect", "noglob", "-":
		return false
	}
	for _, word := range call.Args {
		if !staticApprovalWord(word) {
			return false
		}
	}
	return true
}

func staticApprovalWord(word *syntax.Word) bool {
	for _, part := range word.Parts {
		switch part := part.(type) {
		case *syntax.Lit:
			if !staticApprovalLiteral(part.Value) {
				return false
			}
		case *syntax.SglQuoted:
			if part.Dollar {
				return false
			}
		case *syntax.DblQuoted:
			if part.Dollar {
				return false
			}
			for _, quoted := range part.Parts {
				literal, ok := quoted.(*syntax.Lit)
				if !ok || strings.ContainsRune(literal.Value, '!') {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

func staticApprovalLiteral(literal string) bool {
	// Globs, tilde, and zsh's leading equals expansion can be literal nodes.
	if strings.HasPrefix(literal, "=") || strings.Contains(literal, "==") {
		return false
	}
	for i := 0; i < len(literal); i++ {
		if literal[i] == '\\' && i+1 < len(literal) {
			i++
			continue
		}
		if strings.ContainsRune("\\$`*?[]{}~^!#", rune(literal[i])) {
			return false
		}
	}
	return true
}
