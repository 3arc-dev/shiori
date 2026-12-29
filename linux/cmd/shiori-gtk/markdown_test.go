package main

import (
	"encoding/xml"
	"image"
	"image/png"
	"io"
	"slices"
	"strings"
	"testing"
)

func TestMermaidFences(t *testing.T) {
	const diagram = "graph LR; A[<tag> & #:ab] --> B"
	remaining := 2
	got := messageParts("#:ab\r\n  ~~~Mermaid \r\n"+diagram+"\r\n~~~~\r\n**end**", &remaining)
	want := []messagePart{
		{markup: `<a href="shiori://session/ab">#:ab</a>`},
		{diagram: diagram},
		{markup: "<b>end</b>"},
	}
	if !slices.Equal(got, want) || remaining != 1 {
		t.Fatalf("parts = %#v, remaining = %d", got, remaining)
	}
	// Steering splits an answer into multiple calls, sharing one limit.
	block := "```mermaid\nA --> B\n```"
	got = messageParts(block+"\n"+block, &remaining)
	if !slices.Equal(got, []messagePart{{diagram: "A --> B"}, {code: "A --> B", language: "mermaid"}}) || remaining != 0 {
		t.Fatalf("parts = %#v, remaining = %d", got, remaining)
	}
	for _, source := range []string{
		"````md\n" + block + "\n````", "~~~mermaid\nA\n```", "```mermaid\nA\n```more",
		"~~~mermaid\n \t\n~~~", "~~~mermaid\n" + strings.Repeat("x", maxDiagramBytes+1) + "\n~~~",
	} {
		remaining = 1
		if !slices.Equal(messageParts(source, &remaining), messageParts(source, nil)) || remaining != 1 {
			t.Fatalf("unexpected diagram from %.50q", source)
		}
	}
}

func TestMessageCodeIsLiteralAndCopyable(t *testing.T) {
	const source = "  a < b\n  | a | b |\n  | - | - |\n  **bold** #:abc\n  https://example.org"
	for _, fence := range []string{"```go", "~~~go"} {
		got := messageParts("before\n"+fence+"\n"+source+"\n"+fence[:3]+"\nafter", nil)
		want := []messagePart{{markup: "before"}, {code: source, language: "go"}, {markup: "after"}}
		if !slices.Equal(got, want) {
			t.Fatalf("parts = %#v", got)
		}
	}
}

func TestDiagramReuse(t *testing.T) {
	d := diagramRenderer{recent: []diagramResult{{source: "A"}, {source: "B"}, {source: "C"}, {source: "D"}}}
	if _, ok := d.lookup("A"); !ok || d.recent[0].source != "B" || d.recent[3].source != "A" {
		t.Fatal("last accessed diagram must be retained on eviction, even if rendering failed")
	}
}

func TestDiagramPNG(t *testing.T) {
	for _, size := range []image.Point{{X: 1600, Y: 2}, {X: 2, Y: 2400}, {X: 1601, Y: 1}, {X: 1, Y: 2401}} {
		var data diagramPNG
		if err := png.Encode(&data, image.NewGray(image.Rectangle{Max: size})); err != nil {
			t.Fatal(err)
		}
		if data.validSize() != (size.X <= 1600 && size.Y <= 2400) {
			t.Fatalf("unexpected size check for %v", size)
		}
	}
	data := diagramPNG("not a PNG")
	if data.validSize() {
		t.Fatal("accepted non-PNG")
	}
	if n, err := data.Write(make([]byte, 16<<20)); n != 0 || err != io.ErrShortBuffer {
		t.Fatalf("oversize write = %d, %v", n, err)
	}
}

func checkedMessageMarkup(t *testing.T, source string) string {
	t.Helper()
	got := messageParts(source, nil)[0].markup
	var root struct{}
	if err := xml.Unmarshal([]byte("<root>"+got+"</root>"), &root); err != nil {
		t.Fatalf("malformed markup %q: %v", got, err)
	}
	return got
}

func TestMessageMarkup(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{"a &amp; b<br>c&#124;d", "a &amp; b\nc|d"},
		{"## A & B\r\n  - **bold** `x < y`", "<big><b>A &amp; B</b></big>\n  • <b>bold</b> <tt>x &lt; y</tt>"},
		{`<a href="file:///tmp">'&</a>`, `&lt;a href=&#34;file:///tmp&#34;&gt;&#39;&amp;&lt;/a&gt;`},
		{"a\x00\x1b\xff\u0085\ufffe\uffff\tb", "a������\tb"},
		{`[<x>&"'](https://example.com/?a=1&b=2)`, `<a href="https://example.com/?a=1&amp;b=2">&lt;x&gt;&amp;&#34;&#39;</a>`},
		{"d2#:ab", `<a href="shiori://session/d2%23:ab">d2#:ab</a>`},
		{"http://example.org/#:ab.", `<a href="http://example.org/#:ab">http://example.org/#:ab</a>.`},
		{"次は#:7Bと **#5a5** #123は#:123で", `次は<a href="shiori://session/7B">#:7B</a>と <b><a href="shiori://session/5a5">#5a5</a></b> #123は<a href="shiori://session/123">#:123</a>で`},
		{"[go](shiori://thread/a-b_1) shiori://session/AB1", `<a href="shiori://thread/a-b_1">go</a> <a href="shiori://session/AB1">shiori://session/AB1</a>`},
		{"[#:ab](https://example.org)", `<a href="https://example.org">#:ab</a>`},
		{"[file](file:///tmp/a.go#L1)", `<a href="shiori-preview:file:%2F%2F%2Ftmp%2Fa.go%23L1">file</a>`},
		{"[A&B](docs/a&b.md)", `<a href="shiori-preview:docs%2Fa&amp;b.md">A&amp;B</a>`},
	} {
		if got := checkedMessageMarkup(t, tc.source); got != tc.want {
			t.Errorf("%q: got %q, want %q", tc.source, got, tc.want)
		}
	}
}

func TestMessageMarkupNoLinks(t *testing.T) {
	for _, source := range []string{
		"#123 #a #123xyz #face-book #topic #ab_1 ##:7b foo#:7b /#abc \\#abc",
		"`#:ab http://example.org` ``[link](shiori://session/ab)``",
		"````go\n#abc\n```\nhttps://example.org\n````",
		"``a ` #:ab https://example.org ` b``",
		"~~~\n[link](https://example.org) <b> #:ab",
		"[x](javascript:alert) [x](data:text/plain,abc) [x](../file#abc)",
		"https:///path http://:80 http://example.org:bad https://example.org/%zz",
		"[x](http://bad host) [x](https://example.org/\" onclick=\"x) [x](https://example.org/\xff)",
		"shiori://session/ab? shiori://session/ab# shiori://session/Kb shiori://session/%61b",
		"shiori://other/ab shiori://session/ shiori://thread/a/b shiori://session/-id",
		"shiori://user@session/ab shiori://thread:80/ab shiori://session/a?x shiori://thread/a#abc",
		"shiori://session/bad%20id shiori://session/" + strings.Repeat("a", 129),
	} {
		if got := checkedMessageMarkup(t, source); strings.Contains(got, "<a ") {
			t.Errorf("unexpected link in %q: %s", source, got)
		}
	}
}

func TestPreviewLink(t *testing.T) {
	for raw, want := range map[string]fileLink{
		"docs/guide.md":                   {"docs/guide.md", 0, 0},
		"main.go:120:9":                   {"main.go", 120, 120},
		"file:///work/notes%20v2.md#L2-8": {"/work/notes v2.md", 2, 8},
		"src/lib.rs#L4C5-L9C8":            {"src/lib.rs", 4, 9},
	} {
		if got, ok := parseFileLink(raw); !ok || got != want {
			t.Errorf("%q parsed as %#v, %v", raw, got, ok)
		}
	}
	for _, raw := range []string{"https://example.org/docs.md", "file://host/docs.md", "//host/docs.md", "../a.sh", "src/%2e%2e/a.sh", "x%00.txt", "file:cmd.sh", ".env.json", "src/a.go#L5-L2", "a.go#L1x", "src/a.go#L0", "javascript:alert.js", "shiori-preview:foo.md", "docs/x.md?run"} {
		if _, ok := parseFileLink(raw); ok {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestMarkdownTablesAmongMessages(t *testing.T) {
	md := "## 変更\n\n" + `| # | 内容 | 修正 |
| :--- | :---: | ---: |
| 1 | ` + "`a\\|b`" + ` と **強調** | [詳細][ref] |
| 2 | | 数字の後 |
| | | |
| 4 | a\|b | [file](docs/file.md#L2) |
| 5 | #:abc |

通常の[参照][ref]

## 検証

A | B
--|--
x | y

| C | D |
|---|---|

[ref]: https://example.org/doc`
	parts := messageParts(strings.ReplaceAll(md, "\n", "\r\n"), nil)
	if len(parts) != 5 || parts[0].markup != "<big><b>変更</b></big>" || parts[1].table == nil ||
		!strings.Contains(parts[2].markup, `通常の<a href="https://example.org/doc">参照</a>`) ||
		!strings.Contains(parts[2].markup, "<big><b>検証</b></big>") ||
		parts[3].table == nil || len(parts[3].table.rows) != 2 || parts[4].table == nil || len(parts[4].table.rows) != 1 {
		t.Fatalf("unexpected message parts %#v", parts)
	}
	table := parts[1].table
	if !slices.Equal(table.align, []float32{0, .5, 1}) {
		t.Fatalf("alignment: %v", table.align)
	}
	want := [][]string{
		{"#", "内容", "修正"},
		{"1", "<tt>a|b</tt> と <b>強調</b>", `<a href="https://example.org/doc">詳細</a>`},
		{"2", "", "数字の後"},
		{"", "", ""},
		{"4", "a|b", `<a href="shiori-preview:docs%2Ffile.md%23L2">file</a>`},
		{"5", `<a href="shiori://session/abc">#:abc</a>`, ""},
	}
	if !slices.EqualFunc(table.rows, want, slices.Equal[[]string]) {
		t.Fatalf("cells = %#v", table.rows)
	}
}

func TestMarkdownTableBoundaries(t *testing.T) {
	for _, s := range []string{"a | b\n---|oops\nx | y", "a | b\n---|", "a | b\n--", "a | b\n--|--\n" + strings.Repeat("c\n", 2500)} {
		parts := messageParts(s, nil)
		if len(parts) != 1 || parts[0].table != nil || !strings.Contains(parts[0].markup, "|") {
			t.Errorf("unexpected table from %.30q", s)
		}
	}
	parts := messageParts("left | right\n--|--\n<b> | [denied](javascript:alert)\n`#:abc` | <a href=\"file:///a\">", nil)
	if len(parts) != 1 || parts[0].table == nil {
		t.Fatal(parts)
	}
	for _, row := range parts[0].table.rows {
		for _, cell := range row {
			if strings.Contains(cell, "<a ") || strings.Contains(cell, "<b>") {
				t.Errorf("unsafe markup: %s", cell)
			}
		}
	}
}

func TestMarkdownListsAndDecorations(t *testing.T) {
	got := checkedMessageMarkup(t, "3. 一\n1. 二\n   - [x] *done*\n   - [ ] ~~todo~~\n\n> __引用__")
	for _, part := range []string{"3. 一\n4. 二", "  <tt>[✓]</tt> <i>done</i>", "  <tt>[ ]</tt> <s>todo</s>", "▏ <b>引用</b>"} {
		if !strings.Contains(got, part) {
			t.Errorf("missing %q in %q", part, got)
		}
	}
	if parts := messageParts("one\n\n---\n\ntwo", nil); len(parts) != 3 || !parts[1].rule {
		t.Fatal(parts)
	}
}

func TestPromptBreak(t *testing.T) {
	for _, tc := range []struct {
		before string
		erase  int
		insert string
	}{
		{"本文", 0, "\n"},
		{"- 項目", 0, "\n- "},
		{"*  **太字**", 0, "\n*  "},
		{"9. 絵文字🍵", 0, "\n10. "},
		{"3) 段落", 0, "\n4) "},
		{"- 親\n  + [X] 完了", 0, "\n  + [ ] "},
		{"> - [ ] quoted", 0, "\n> - [ ] "},
		{"- 親\n  - 子\n  - ", 4, ""},
		{"見出し\n- ", 0, "\n"}, // Setext heading underline, not a list item.
		{"- [x] 済\n- [ ] ", 6, ""},
		{"1. foo\n2. ", 3, ""},
		{"- 日本語\n- 　", 3, ""},
		{"> - ", 2, ""},
		{"-option", 0, "\n"},
		{"1.2.3", 0, "\n"},
		{"---", 0, "\n"},
		{"```shell\n- verbatim", 0, "\n"},
		{"~~~\n1. code", 0, "\n"},
		{"    - code", 0, "\n"},
		{"表 | header\n---|---\nhello | - item", 0, "\n"},
	} {
		erase, insert := promptBreak(tc.before, true)
		if erase != tc.erase || insert != tc.insert {
			t.Errorf("after %q: got (%d,%q), want (%d,%q)", tc.before, erase, insert, tc.erase, tc.insert)
		}
	}
	if n, s := promptBreak("- ", false); n != 0 || s != "\n" {
		t.Fatal("must not erase a nonempty item when splitting at its start")
	}
}

func TestPromptStylesKeepSourcePositions(t *testing.T) {
	source := "# 見出し🍵\n\n- [x] **重要** と *斜体* ~~済~~ [資料](doc.md) `code`\n\n```sh\n- **plain**\n```"
	got := map[string][]string{}
	promptStyles(source, func(name string, start, end int) { got[name] = append(got[name], source[start:end]) })
	for name, want := range map[string][]string{
		"marker": {"- [x] "}, "heading1": {"見出し🍵"}, "bold": {"重要"}, "italic": {"斜体"}, "strike": {"済"}, "link": {"資料"}, "code": {"code", "- **plain**\n"},
	} {
		if !slices.Equal(got[name], want) {
			t.Errorf("tag %s on %q want %q", name, got[name], want)
		}
	}
}
