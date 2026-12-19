package matrix

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"strings"
)

// glyphs is a 5x7 bitmap font for lowercase hex digits, so the image case
// draws its code with the standard library alone.
var glyphs = map[rune][7]string{
	'0': {".###.", "#...#", "#..##", "#.#.#", "##..#", "#...#", ".###."},
	'1': {"..#..", ".##..", "..#..", "..#..", "..#..", "..#..", ".###."},
	'2': {".###.", "#...#", "....#", "...#.", "..#..", ".#...", "#####"},
	'3': {"#####", "...#.", "..#..", "...#.", "....#", "#...#", ".###."},
	'4': {"...#.", "..##.", ".#.#.", "#..#.", "#####", "...#.", "...#."},
	'5': {"#####", "#....", "####.", "....#", "....#", "#...#", ".###."},
	'6': {"..##.", ".#...", "#....", "####.", "#...#", "#...#", ".###."},
	'7': {"#####", "....#", "...#.", "..#..", ".#...", ".#...", ".#..."},
	'8': {".###.", "#...#", "#...#", ".###.", "#...#", "#...#", ".###."},
	'9': {".###.", "#...#", "#...#", ".####", "....#", "...#.", ".##.."},
	'a': {".....", ".....", ".###.", "....#", ".####", "#...#", ".####"},
	'b': {"#....", "#....", "#.##.", "##..#", "#...#", "#...#", "####."},
	'c': {".....", ".....", ".###.", "#....", "#....", "#...#", ".###."},
	'd': {"....#", "....#", ".##.#", "#..##", "#...#", "#...#", ".####"},
	'e': {".....", ".....", ".###.", "#...#", "#####", "#....", ".###."},
	'f': {"..##.", ".#..#", ".#...", "###..", ".#...", ".#...", ".#..."},
}

// badgePNG draws code in black on white and returns it as base64 PNG, the
// form an MCP image content item carries.
func badgePNG(code string) string {
	const scale, gap, margin = 10, 2, 3
	code = strings.ToLower(code)
	cols := len(code)*(5+gap) - gap + 2*margin
	rows := 7 + 2*margin
	img := image.NewGray(image.Rect(0, 0, cols*scale, rows*scale))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	for i, r := range code {
		g, ok := glyphs[r]
		if !ok {
			continue
		}
		x0 := margin + i*(5+gap)
		for y, line := range g {
			for x, c := range line {
				if c != '#' {
					continue
				}
				for dy := range scale {
					for dx := range scale {
						img.SetGray((x0+x)*scale+dx, (margin+y)*scale+dy, color.Gray{})
					}
				}
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}
