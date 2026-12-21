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
	if !slices.Equal(got, []messagePart{{diagram: "A --> B"}, {markup: "<tt>A --&gt; B</tt>"}}) || remaining != 0 {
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
		{"## A & B\r\n  - **bold** `x < y`", "<big><b>A &amp; B</b></big>\n  • <b>bold</b> <tt>x &lt; y</tt>"},
		{`<a href="file:///tmp">'&</a>`, `&lt;a href=&#34;file:///tmp&#34;&gt;&#39;&amp;&lt;/a&gt;`},
		{"a\x00\x1b\xff\u0085\ufffe\uffff\tb", "a������\tb"},
		{`[<x>&"'](https://example.com/?a=1&b=2)`, `<a href="https://example.com/?a=1&amp;b=2">&lt;x&gt;&amp;&#34;&#39;</a>`},
		{"http://example.org/#:ab.", `<a href="http://example.org/#:ab">http://example.org/#:ab</a>.`},
		{"次は#:7Bと **#5a5** #123は#:123で", `次は<a href="shiori://session/7B">#:7B</a>と <b><a href="shiori://session/5a5">#5a5</a></b> #123は<a href="shiori://session/123">#:123</a>で`},
		{"[go](shiori://thread/a-b_1) shiori://session/AB1", `<a href="shiori://thread/a-b_1">go</a> <a href="shiori://session/AB1">shiori://session/AB1</a>`},
		{"[#:ab](https://example.org)", `<a href="https://example.org">#:ab</a>`},
		{"before\n```go\n  a < b\n```\nafter", "before\n<tt>  a &lt; b</tt>\nafter"},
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
