package main

import (
	"html"
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// Match whole tokens in source order. Never scan generated markup or link labels.
var messageToken = regexp.MustCompile(
	"``([^`]|`[^`])+``|`[^`]+`|" +
		`\[[^\[\]]+\]\([^)]*\)|\*\*[^*\x60]+\*\*|` +
		`[A-Za-z][A-Za-z0-9+.-]*://[^\s\p{Z}<>"\x60*。、]+|#:?[\w-]{2,}`)

var messageSessionPath = regexp.MustCompile(`^/[A-Za-z0-9][\w-]{0,127}$`)
var messageLegacyRef = regexp.MustCompile(`^#[0-9]*[a-fA-F][0-9a-fA-F]*$`)
var messageRefPrefix = regexp.MustCompile(`[\w#/\\]`)

const maxDiagramBytes = 32 << 10

type messagePart struct {
	markup, diagram string
}

// Keep the ordinary escaped code block until a matching closing fence is seen.
// One turn shares its diagram budget across the prompt, steering and replies.
func messageParts(text string, remaining *int) []messagePart {
	text = strings.Map(func(r rune) rune {
		if r == '\uFFFE' || r == '\uFFFF' || (unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r') {
			return unicode.ReplacementChar
		}
		return r
	}, strings.ReplaceAll(text, "\r\n", "\n"))

	var parts []messagePart
	var out strings.Builder
	var fence string
	var offset, diagramStart, markupStart int
	first := true
	for line := range strings.SplitSeq(text, "\n") {
		lineStart := offset
		offset += len(line) + 1
		body := strings.TrimLeft(line, " \t")
		if fence != "" {
			if strings.HasPrefix(body, fence) && strings.TrimLeft(strings.TrimRight(body, " \t"), fence[:1]) == "" {
				if diagramStart != 0 {
					source := strings.TrimSuffix(text[diagramStart:lineStart], "\n")
					if len(source) <= maxDiagramBytes && strings.TrimSpace(source) != "" {
						if markupStart > 0 {
							parts = append(parts, messagePart{markup: out.String()[:markupStart]})
						}
						parts = append(parts, messagePart{diagram: strings.Clone(source)})
						*remaining--
						out.Reset()
						first = true
					}
					diagramStart = 0
				}
				fence = ""
				continue
			}
		} else if strings.HasPrefix(body, "```") || strings.HasPrefix(body, "~~~") {
			suffix := strings.TrimLeft(body, body[:1])
			if body[0] == '~' || !strings.Contains(suffix, "`") {
				fence = body[:len(body)-len(suffix)]
				if remaining != nil && *remaining > 0 && strings.EqualFold(strings.TrimSpace(suffix), "mermaid") {
					diagramStart, markupStart = offset, out.Len()
				}
				continue
			}
		}
		if !first {
			out.WriteByte('\n')
		}
		first = false
		if fence != "" {
			out.WriteString("<tt>" + html.EscapeString(line) + "</tt>")
			continue
		}
		out.WriteString(line[:len(line)-len(body)])
		marker, rest, _ := strings.Cut(body, " ")
		switch marker {
		case "#", "##", "###", "####", "#####", "######":
			if rest != "" {
				out.WriteString("<big><b>" + messageInline(rest) + "</b></big>")
				continue
			}
		case "-", "*", "+":
			if rest != "" {
				body = "• " + rest
			}
		}
		out.WriteString(messageInline(body))
	}
	if out.Len() != 0 || len(parts) == 0 {
		parts = append(parts, messagePart{markup: out.String()})
	}
	return parts
}

func messageInline(line string) string {
	var out strings.Builder
	last := 0
	for _, span := range messageToken.FindAllStringIndex(line, -1) {
		start, end := span[0], span[1]
		out.WriteString(html.EscapeString(line[last:start]))
		token := line[start:end]
		last = end
		label, target := token, token
		switch token[0] {
		case '`':
			out.WriteString("<tt>" + html.EscapeString(strings.Trim(token, "`")) + "</tt>")
			continue
		case '*':
			out.WriteString("<b>" + messageInline(token[2:len(token)-2]) + "</b>")
			continue
		case '[':
			label, target, _ = strings.Cut(token[1:len(token)-1], "](")
		case '#':
			embedded := start > 0 && messageRefPrefix.MatchString(line[start-1:start])
			if embedded || (!strings.HasPrefix(token, "#:") && !messageLegacyRef.MatchString(token)) {
				out.WriteString(html.EscapeString(token))
				continue
			}
			target = "shiori://session/" + strings.TrimLeft(token, "#:")
		default:
			target = strings.TrimRight(token, ".,;!')」）")
			label = target
			last = start + len(target)
		}
		if token[0] == '[' && !messageLinkAllowed(target) {
			if _, ok := parseFileLink(target); ok {
				out.WriteString(`<a href="shiori-preview:` + html.EscapeString(url.PathEscape(target)) + `">` + html.EscapeString(label) + "</a>")
				continue
			}
		}
		if messageLinkAllowed(target) {
			out.WriteString(`<a href="` + html.EscapeString(target) + `">` + html.EscapeString(label) + "</a>")
		} else {
			out.WriteString(html.EscapeString(line[start:last]))
		}
	}
	out.WriteString(html.EscapeString(line[last:]))
	return out.String()
}

func messageLinkAllowed(target string) bool {
	if strings.ContainsAny(target, "\\<>\"\uFFFD") || strings.IndexFunc(target, unicode.IsSpace) >= 0 {
		return false
	}
	u, err := url.Parse(target)
	if err != nil {
		return false
	}
	if u.Scheme == "shiori" {
		host := strings.ToLower(u.Host)
		return (host == "session" || host == "thread") && u.User == nil &&
			!strings.ContainsAny(target, "?#") && messageSessionPath.MatchString(u.EscapedPath())
	}
	return (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != ""
}
