package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
	"golang.org/x/term"
)

// writePairingOutput keeps redirected output machine-readable and renders a QR on a terminal.
func writePairingOutput(out io.Writer, uri string) error {
	f, ok := out.(*os.File)
	return writePairingOutputMode(out, uri, ok && term.IsTerminal(int(f.Fd())))
}

func writePairingOutputMode(out io.Writer, uri string, terminal bool) error {
	if !terminal {
		_, err := fmt.Fprintln(out, uri)
		return err
	}
	qr, err := qrcode.New(uri, qrcode.Medium)
	if err != nil {
		return err
	}
	// Bitmap includes the QR standard's four-module quiet zone.
	bitmap := qr.Bitmap()
	var text strings.Builder
	text.WriteString("\x1b[30;47m")
	for y := 0; y < len(bitmap); y += 2 {
		for x := range bitmap[y] {
			top := bitmap[y][x]
			bottom := y+1 < len(bitmap) && bitmap[y+1][x]
			switch {
			case top && bottom:
				text.WriteRune('█')
			case top:
				text.WriteRune('▀')
			case bottom:
				text.WriteRune('▄')
			default:
				text.WriteByte(' ')
			}
		}
		text.WriteString("\x1b[0m\n\x1b[30;47m")
	}
	text.WriteString("\x1b[0m")
	_, err = io.WriteString(out, text.String())
	return err
}
