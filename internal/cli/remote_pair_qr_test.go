package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	qrcode "github.com/skip2/go-qrcode"
)

func TestPairingOutput(t *testing.T) {
	const uri = "shiori-pair://v1?url=https%3A%2F%2F100.64.0.1%3A4318&pin=example&code=example"
	var out bytes.Buffer
	if err := writePairingOutput(&out, uri); err != nil || out.String() != uri+"\n" {
		t.Fatalf("redirected output = %q, err = %v", out.String(), err)
	}
	out.Reset()
	if err := writePairingOutputMode(&out, uri, true); err != nil {
		t.Fatal(err)
	}
	qr, err := qrcode.New(uri, qrcode.Medium)
	if err != nil {
		t.Fatal(err)
	}
	bitmap := qr.Bitmap()
	lines := strings.Split(strings.TrimSuffix(strings.TrimPrefix(out.String(), "\x1b[30;47m"), "\x1b[0m\n\x1b[30;47m\x1b[0m"), "\x1b[0m\n\x1b[30;47m")
	if len(lines) != (len(bitmap)+1)/2 {
		t.Fatalf("got %d rows for %d modules", len(lines), len(bitmap))
	}
	for y, line := range lines {
		row := []rune(line)
		if len(row) != len(bitmap) {
			t.Fatalf("row %d has %d columns, want %d", y, len(row), len(bitmap))
		}
		for x, char := range row {
			top := char == '█' || char == '▀'
			bottom := char == '█' || char == '▄'
			if !strings.ContainsRune(" █▀▄", char) || top != bitmap[2*y][x] || (2*y+1 < len(bitmap) && bottom != bitmap[2*y+1][x]) {
				t.Fatalf("incorrect module at %d,%d", x, 2*y)
			}
		}
	}
}

type failingPairWriter struct{}

func (failingPairWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestPairingOutputWriteError(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		if err := writePairingOutputMode(failingPairWriter{}, "example", terminal); err == nil {
			t.Fatalf("terminal=%v: expected write error", terminal)
		}
	}
}
