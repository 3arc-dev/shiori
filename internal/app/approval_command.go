package app

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

func approvalCommandCandidates(command string) []string {
	var parts []string
	if everyApprovalCall(command, func(text string, _ *syntax.CallExpr) bool {
		if !slices.Contains(parts, text) {
			parts = append(parts, text)
		}
		return true
	}) {
		return parts
	}

	source := unwrapApprovalShell(command)
	file := parseApprovalCommand(source)
	if file == nil {
		return nil
	}
	var candidates []string
	var collect func(*syntax.Stmt)
	collect = func(stmt *syntax.Stmt) {
		if binary, ok := stmt.Cmd.(*syntax.BinaryCmd); ok && plainApprovalStatement(stmt) {
			switch binary.Op {
			case syntax.Pipe, syntax.AndStmt, syntax.OrStmt:
				collect(binary.X)
				collect(binary.Y)
				return
			}
		}
		part := *stmt
		if stmt.Semicolon.IsValid() && !stmt.Background && !stmt.Coprocess {
			part.Semicolon = syntax.Pos{}
		}
		start, end := part.Pos().Offset(), part.End().Offset()
		if start < end && end <= uint(len(source)) {
			candidate := source[start:end]
			if !slices.Contains(candidates, candidate) {
				candidates = append(candidates, candidate)
			}
		}
	}
	for _, stmt := range file.Stmts {
		collect(stmt)
	}
	return candidates
}

func matchesApprovalCommand(command string, patterns []*regexp.Regexp) bool {
	if len(patterns) == 0 {
		return false
	}
	return everyApprovalCall(command, func(text string, _ *syntax.CallExpr) bool {
		for _, pattern := range patterns {
			if pattern.MatchString(text) {
				return true
			}
		}
		return false
	})
}

func everyApprovalCall(command string, match func(string, *syntax.CallExpr) bool) bool {
	return walkApprovalCalls(command, match, 0)
}
func walkApprovalCalls(command string, match func(string, *syntax.CallExpr) bool, depth int) bool {
	if depth > 8 {
		return false
	}
	file := parseApprovalCommand(command)
	if file == nil {
		return false
	}
	for _, stmt := range file.Stmts {
		if !matchesApprovalStatement(command, stmt, match, depth) {
			return false
		}
	}
	return true
}

func matchesApprovalStatement(source string, stmt *syntax.Stmt, match func(string, *syntax.CallExpr) bool, depth int) bool {
	if !plainApprovalStatement(stmt) {
		return false
	}
	switch cmd := stmt.Cmd.(type) {
	case *syntax.BinaryCmd:
		switch cmd.Op {
		case syntax.Pipe, syntax.AndStmt, syntax.OrStmt:
			return matchesApprovalStatement(source, cmd.X, match, depth) && matchesApprovalStatement(source, cmd.Y, match, depth)
		}
	case *syntax.CallExpr:
		if !staticApprovalCall(cmd) {
			return false
		}
		start, end := cmd.Pos().Offset(), cmd.End().Offset()
		if start >= end || end > uint(len(source)) {
			return false
		}
		text := source[start:end]
		if len(cmd.Args) == 3 {
			if script := unwrapApprovalShell(text); script != text {
				return walkApprovalCalls(script, match, depth+1)
			}
		}
		return match(text, cmd)
	}
	return false
}

// Decode the shell's single script argument so the allowlist is checked
// against the commands the shell sees.
func unwrapApprovalShell(command string) string {
	file := parseApprovalCommand(command)
	if file == nil || len(file.Stmts) != 1 {
		return command
	}
	stmt := file.Stmts[0]
	call, ok := stmt.Cmd.(*syntax.CallExpr)
	if !ok || !plainApprovalStatement(stmt) || stmt.Semicolon.IsValid() ||
		len(call.Args) != 3 || !staticApprovalCall(call) {
		return command
	}
	argv, err := expand.Fields(nil, call.Args...)
	if err != nil || len(argv) != 3 {
		return command
	}
	switch argv[0] {
	case "bash", "sh", "zsh", "/bin/sh", "/bin/bash", "/bin/zsh", "/usr/bin/sh", "/usr/bin/bash", "/usr/bin/zsh":
	default:
		return command
	}
	if flag := argv[1]; flag != "-c" && flag != "-lc" {
		return command
	}
	return argv[2]
}

func parseApprovalCommand(command string) *syntax.File {
	const maxApprovalCommandBytes = 16 * 1024
	if len(command) > maxApprovalCommandBytes || !utf8.ValidString(command) || strings.ContainsAny(command, "\x00\r") {
		return nil
	}
	parser := syntax.NewParser(syntax.KeepComments(true))
	file, err := parser.Parse(strings.NewReader(command), "")
	if err != nil || len(file.Stmts) == 0 || len(file.Last) != 0 {
		return nil
	}
	return file
}

func plainApprovalStatement(stmt *syntax.Stmt) bool {
	return len(stmt.Redirs) == 0 && len(stmt.Comments) == 0 && !stmt.Background && !stmt.Coprocess && !stmt.Negated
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
