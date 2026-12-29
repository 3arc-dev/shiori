package main

import (
	"bytes"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	ext "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// Goldmark pads every table row to the full column count. Bound that expansion
// before allocating a grid of selectable GTK labels. Oversize tables stay text.
type messageTables struct{ parser.ParagraphTransformer }

func (t messageTables) Transform(p *ast.Paragraph, r text.Reader, pc parser.Context) {
	lines := p.Lines()
	for i := 1; i < lines.Len(); i++ {
		line := lines.At(i)
		if pipes := bytes.Count(line.Value(r.Source()), []byte("|")); pipes > 0 && (pipes+1)*(lines.Len()-i) > 4096 {
			return
		}
	}
	t.ParagraphTransformer.Transform(p, r, pc)
}

// Use the same syntax tree for rendered messages and source highlighting.
// Never feed Markdown HTML to GTK or load resources referenced by a message.
var markdown = goldmark.New(
	goldmark.WithExtensions(extension.TaskList, extension.Strikethrough),
	goldmark.WithParserOptions(
		parser.WithParagraphTransformers(util.Prioritized(messageTables{extension.NewTableParagraphTransformer()}, 200)),
		parser.WithASTTransformers(util.Prioritized(extension.NewTableASTTransformer(), 0)),
	),
).Parser()

var messageToken = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s\p{Z}<>"\x60*。、]+|(?:[A-Za-z0-9]{1,2}#:|#:?)[\w-]{2,}`)
var messageSessionPath = regexp.MustCompile(`^/(?:[A-Za-z0-9]{1,2}%23:)?[A-Za-z0-9][\w-]{0,127}$`)
var messageLegacyRef = regexp.MustCompile(`^#[0-9]*[a-fA-F][0-9a-fA-F]*$`)
var messageRefPrefix = regexp.MustCompile(`[\w#/\\]`)

const maxDiagramBytes = 32 << 10

type messageTable struct {
	align []float32
	rows  [][]string // Header first, then body. Each cell contains escaped Pango markup.
}

type messagePart struct {
	markup, diagram string
	code, language  string
	table           *messageTable
	rule            bool
}

func messageRune(r rune) rune {
	if r == '\uFFFE' || r == '\uFFFF' || (unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r') {
		return unicode.ReplacementChar
	}
	return r
}

func messageParts(raw string, remaining *int) []messagePart {
	source := []byte(strings.Map(messageRune, strings.ReplaceAll(raw, "\r\n", "\n")))
	doc := markdown.Parse(text.NewReader(source))
	var parts []messagePart
	var out strings.Builder
	flush := func() {
		if out.Len() > 0 {
			parts = append(parts, messagePart{markup: out.String()})
			out.Reset()
		}
	}
	var blocks func(ast.Node, string, string)
	blocks = func(parent ast.Node, indent, marker string) {
		for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
			var body string
			switch n := child.(type) {
			case *ast.Paragraph, *ast.TextBlock:
				body = messageInline(n, source, true)
			case *ast.Heading:
				body = "<big><b>" + messageInline(n, source, true) + "</b></big>"
			case *ast.List:
				left := indent
				if parent.Kind() == ast.KindListItem {
					left += "  "
				} else if parent.Kind() == ast.KindDocument {
					start := bytes.LastIndexByte(source[:n.Pos()], '\n') + 1
					left += html.EscapeString(string(source[start:n.Pos()]))
				}
				ordinal := n.Start
				for item := n.FirstChild(); item != nil; item = item.NextSibling() {
					bullet := "• "
					if n.IsOrdered() {
						bullet = strconv.Itoa(ordinal) + ". "
						ordinal++
					} else if first := item.FirstChild(); first != nil {
						if _, task := first.FirstChild().(*ext.TaskCheckBox); task {
							bullet = ""
						}
					}
					blocks(item, left, bullet)
				}
				continue
			case *ast.Blockquote:
				blocks(n, indent+"▏ ", marker)
				marker = ""
				continue
			case *ext.Table:
				flush()
				table := &messageTable{align: make([]float32, len(n.Alignments))}
				for i, a := range n.Alignments {
					switch a {
					case ext.AlignCenter:
						table.align[i] = 0.5
					case ext.AlignRight:
						table.align[i] = 1
					}
				}
				for row := n.FirstChild(); row != nil; row = row.NextSibling() {
					cells := make([]string, 0, len(n.Alignments))
					for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
						cells = append(cells, messageInline(cell, source, true))
					}
					table.rows = append(table.rows, cells)
				}
				parts = append(parts, messagePart{table: table})
				continue
			case *ast.ThematicBreak:
				flush()
				parts = append(parts, messagePart{rule: true})
				continue
			case *ast.FencedCodeBlock, *ast.CodeBlock:
				code := strings.TrimSuffix(string(n.Lines().Value(source)), "\n")
				if code == "" {
					continue
				}
				flush()
				part := messagePart{code: code}
				if fence, ok := n.(*ast.FencedCodeBlock); ok {
					part.language = string(fence.Language(source))
					if remaining != nil && *remaining > 0 && closedDiagram(fence, source, code) {
						part = messagePart{diagram: code}
						*remaining--
					}
				}
				parts = append(parts, part)
				continue
			case *ast.HTMLBlock:
				raw := string(n.Lines().Value(source))
				if n.HasClosure() {
					raw += string(n.ClosureLine.Value(source))
				}
				body = html.EscapeString(strings.TrimSuffix(raw, "\n"))
			default:
				continue
			}
			if out.Len() > 0 {
				out.WriteByte('\n')
				if parent.Kind() != ast.KindListItem && bytes.HasSuffix(bytes.TrimRight(source[:child.Pos()], " \t"), []byte("\n\n")) {
					out.WriteByte('\n')
				}
			}
			out.WriteString(indent)
			out.WriteString(marker)
			marker = ""
			out.WriteString(body)
		}
	}
	blocks(doc, "", "")
	flush()
	if len(parts) == 0 {
		parts = append(parts, messagePart{markup: html.EscapeString(string(source))})
	}
	return parts
}

// Streaming and unterminated fences must keep showing their literal code.
func closedDiagram(n *ast.FencedCodeBlock, src []byte, code string) bool {
	if n.Info == nil || !strings.EqualFold(strings.TrimSpace(string(n.Info.Value(src))), "mermaid") ||
		len(code) > maxDiagramBytes || strings.TrimSpace(code) == "" {
		return false
	}
	start := n.Pos()
	fence := bytes.TrimSpace(src[start:n.Info.Segment.Start])
	end := n.Lines().At(n.Lines().Len() - 1).Stop
	if end >= len(src) || len(fence) < 3 {
		return false
	}
	line, _, _ := bytes.Cut(src[end:], []byte{'\n'})
	line = bytes.TrimSpace(line)
	return bytes.HasPrefix(line, fence) && len(bytes.TrimLeft(line, string(fence[0]))) == 0
}

func messageInline(parent ast.Node, src []byte, links bool) string {
	var out strings.Builder
	for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
		switch n := child.(type) {
		case *ast.Text:
			value := n.Value(src)
			if n.IsRaw() {
				out.WriteString(html.EscapeString(string(value)))
			} else if links {
				out.WriteString(messageText(string(value)))
			} else {
				out.WriteString(escapedText(string(value)))
			}
			if n.SoftLineBreak() || n.HardLineBreak() {
				out.WriteByte('\n')
			}
		case *ast.Emphasis:
			tag := "i"
			if n.Level == 2 {
				tag = "b"
			}
			out.WriteString("<" + tag + ">" + messageInline(n, src, links) + "</" + tag + ">")
		case *ext.Strikethrough:
			out.WriteString("<s>" + messageInline(n, src, links) + "</s>")
		case *ast.CodeSpan:
			out.WriteString("<tt>" + messageInline(n, src, false) + "</tt>")
		case *ast.Link:
			label := messageInline(n, src, false)
			target := string(n.Destination)
			if !links {
				out.WriteString(label)
				continue
			}
			if !messageLinkAllowed(target) {
				if _, ok := parseFileLink(target); !ok {
					out.WriteString("[" + label + "](" + html.EscapeString(target) + ")")
					continue
				}
				target = "shiori-preview:" + url.PathEscape(target)
			}
			out.WriteString(anchor(target, label))
		case *ast.AutoLink:
			label := html.EscapeString(string(n.Label(src)))
			if target := string(n.URL(src)); links && messageLinkAllowed(target) {
				label = anchor(target, label)
			}
			out.WriteString(label)
		case *ast.Image:
			out.WriteString(messageInline(n, src, false))
		case *ast.RawHTML:
			raw := string(n.Segments.Value(src))
			switch strings.ToLower(raw) {
			case "<br>", "<br/>", "<br />":
				out.WriteByte('\n')
			default:
				out.WriteString(html.EscapeString(raw))
			}
		case *ext.TaskCheckBox:
			if n.IsChecked {
				out.WriteString("<tt>[✓]</tt> ")
			} else {
				out.WriteString("<tt>[ ]</tt> ")
			}
		}
	}
	return out.String()
}

func escapedText(s string) string {
	text := util.UnescapePunctuations([]byte(s))
	if strings.Contains(s, "&") {
		text = util.ResolveEntityNames(util.ResolveNumericReferences(text))
		return html.EscapeString(strings.Map(messageRune, string(text)))
	}
	return html.EscapeString(string(text))
}

func anchor(target, label string) string {
	return `<a href="` + html.EscapeString(target) + `">` + label + "</a>"
}

// Only detect session references and bare URLs in ordinary prose.
func messageText(line string) string {
	var out strings.Builder
	last := 0
	for _, span := range messageToken.FindAllStringIndex(line, -1) {
		start, end := span[0], span[1]
		token := line[start:end]
		target := token
		if token[0] == '#' || strings.Contains(token, "#:") && !strings.Contains(token, "://") {
			embedded := start > 0 && messageRefPrefix.MatchString(line[start-1:start])
			if embedded || (!strings.Contains(token, "#:") && !messageLegacyRef.MatchString(token)) {
				continue
			}
			target = "shiori://session/" + strings.Replace(strings.TrimLeft(token, "#:"), "#", "%23", 1)
		} else {
			// Don't turn a rejected Markdown destination into a shorter URL.
			if strings.HasSuffix(line[:start], "](") {
				continue
			}
			target = strings.TrimRight(token, ".,;!')」）")
			end = start + len(target)
		}
		if !messageLinkAllowed(target) {
			continue
		}
		out.WriteString(escapedText(line[last:start]))
		out.WriteString(anchor(target, html.EscapeString(line[start:end])))
		last = end
	}
	out.WriteString(escapedText(line[last:]))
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

var listMarker = regexp.MustCompile(`^([ \t]*(?:>[ \t]*)*)([-+*]|[0-9]{1,9}[.)])([ \t]+)(?:\[[xX ]\]([ \t]+|$))?`)

// Only continue a real list item. The same characters may appear in a code
// block, a table, or a paragraph describing a command-line option.
func promptBreak(before string, atEnd bool) (erase int, insert string) {
	start := strings.LastIndexByte(before, '\n') + 1
	line := before[start:]
	m := listMarker.FindStringSubmatch(line)
	if m == nil {
		return 0, "\n"
	}
	for n := markdown.Parse(text.NewReader([]byte(before))); n != nil; n = n.LastChild() {
		if n.Kind() != ast.KindListItem || n.Pos() != start+len(m[1]) {
			continue
		}
		if strings.TrimSpace(line[len(m[0]):]) == "" {
			if !atEnd {
				return 0, "\n"
			}
			// Exit the list without leaving an extra empty item behind.
			if strings.Contains(m[1], ">") {
				return utf8.RuneCountInString(line[len(m[1]):]), ""
			}
			return utf8.RuneCountInString(line), ""
		}
		marker := m[2]
		if len(marker) > 1 {
			digits := marker[:len(marker)-1]
			num, _ := strconv.Atoi(digits)
			marker = strconv.Itoa(num+1) + marker[len(digits):]
		}
		next := "\n" + m[1] + marker + m[3]
		if m[4] != "" {
			next += "[ ]" + m[4]
		}
		return 0, next
	}
	return 0, "\n"
}

// Ranges refer to bytes in the original UTF-8 draft, including its markers.
// Styling must never replace the source that the editor copies and sends.
func promptStyles(s string, apply func(name string, start, end int)) {
	source := []byte(s)
	doc := markdown.Parse(text.NewReader(source))
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := node.(type) {
		case *ast.ListItem:
			if m := listMarker.Find(source[n.Pos():]); len(m) > 0 {
				apply("marker", n.Pos(), n.Pos()+len(m))
			}
		case *ast.Heading:
			if n.Lines().Len() > 0 {
				first, last := n.Lines().At(0), n.Lines().At(n.Lines().Len()-1)
				if first.Start > n.Pos() {
					apply("muted", n.Pos(), first.Start)
				}
				apply("heading"+strconv.Itoa(n.Level), first.Start, last.Stop)
			}
		case *ast.FencedCodeBlock, *ast.CodeBlock:
			if n.Lines().Len() > 0 {
				first, last := n.Lines().At(0), n.Lines().At(n.Lines().Len()-1)
				apply("code", first.Start, last.Stop)
			}
		case *ast.Text:
			for parent := n.Parent(); parent != nil; parent = parent.Parent() {
				tag := ""
				switch p := parent.(type) {
				case *ast.Emphasis:
					tag = "italic"
					if p.Level == 2 {
						tag = "bold"
					}
				case *ext.Strikethrough:
					tag = "strike"
				case *ast.Link:
					tag = "link"
				case *ast.CodeSpan:
					tag = "code"
				case *ast.Blockquote:
					tag = "muted"
				case *ext.TableHeader:
					tag = "bold"
				}
				if tag != "" {
					apply(tag, n.Segment.Start, n.Segment.Stop)
				}
			}
		}
		return ast.WalkContinue, nil
	})
}
