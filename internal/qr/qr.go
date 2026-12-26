// Package qr renders QR codes as text.
package qr

import (
	"strings"

	"rsc.io/qr"
)

const quiet = 2 // modules of margin; scanners cope with less than the official 4

// Render draws text as a QR code. Colours are set explicitly so that the code
// is dark on light on every terminal theme. The compact form packs two modules
// into one character with half blocks; the wide form uses two spaces per
// module, for terminals whose font draws half blocks badly.
func Render(text string, wide bool) (lines []string, width int, err error) {
	code, err := qr.Encode(text, qr.L)
	if err != nil {
		return nil, 0, err
	}
	size := code.Size + 2*quiet
	black := func(x, y int) bool { return code.Black(x-quiet, y-quiet) }
	const reset = "\x1b[0m"
	if wide {
		for y := range size {
			var b strings.Builder
			for x := range size {
				if black(x, y) {
					b.WriteString("\x1b[48;5;16m  ")
				} else {
					b.WriteString("\x1b[48;5;231m  ")
				}
			}
			lines = append(lines, b.String()+reset)
		}
		return lines, size * 2, nil
	}
	for y := 0; y < size; y += 2 {
		var b strings.Builder
		b.WriteString("\x1b[38;5;16;48;5;231m")
		for x := range size {
			top, bottom := black(x, y), black(x, y+1)
			switch {
			case top && bottom:
				b.WriteString("█")
			case top:
				b.WriteString("▀")
			case bottom:
				b.WriteString("▄")
			default:
				b.WriteString(" ")
			}
		}
		lines = append(lines, b.String()+reset)
	}
	return lines, size, nil
}
