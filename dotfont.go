package main

import (
	"bytes"
	"compress/zlib"
	_ "embed"
	"encoding/binary"
	"math/bits"
	"slices"
	"sort"
	"strings"
)

type dotGlyph struct {
	width int
	dots  [][2]int // Spalte und Reihe, Reihe 0 ist die Oberkante der Großbuchstaben
}

func (g *dotGlyph) draw(rows []string, x, y int) {
	for r, row := range rows {
		g.width = max(g.width, x+len(row))
		for c := range row {
			if row[c] == '#' {
				g.dots = append(g.dots, [2]int{x + c, y + r})
			}
		}
	}
}

func newDotGlyph(rows []string, y int) *dotGlyph {
	g := &dotGlyph{}
	g.draw(rows, 0, y)
	return g
}

// dotTable geht eine Tabelle in fonts/ durch, in jeder Zeile steht vorn der Name:
//   - chars ist die Schrift für allen Fließtext: hinter dem Zeichen stehen die Punktreihen von
//     oben nach unten. Reihe sieben steht auf der Grundlinie, zwei weitere sind Unterlängen,
//     "-" ist eine leere Reihe.
//   - accents enthält je Akzent die Form für gerade und für ungerade Buchstabenbreite, danach
//     Paare aus fertigem Zeichen und Grundbuchstabe. tails ist dasselbe unter dem Buchstaben.
//   - icons sind Zeichen derselben Schrift ab U+E000, alle elf mal elf Punkte groß, also so hoch
//     wie eine Textzeile. In Seite und JavaScript steht dafür der Name als Platzhalter, etwa /*chip*/.
//   - logos und die Zeichen für zh und ja, siehe logoSVGs und hanGlyphs.
func dotTable(table string, fn func(name string, fields []string)) {
	for line := range strings.Lines(asset("fonts/" + table + ".txt")) {
		f := strings.Fields(line)
		fn(f[0], f[1:])
	}
}

// dotGlyphs liest die Tabellen. icons sind Paare aus Platzhalter und Zeichen.
func dotGlyphs() (glyphs map[rune]*dotGlyph, icons []string) {
	glyphs = map[rune]*dotGlyph{' ': {width: 3}, '\u00a0': {width: 3}, '\u202f': {width: 2}}
	add := func(name string, rows []string) { glyphs[[]rune(name)[0]] = newDotGlyph(rows, 0) }
	dotTable("chars", add)
	compose := func(below bool) func(string, []string) {
		return func(name string, f []string) {
			add(name, strings.Split(f[0], "/"))
			for _, pair := range f[2:] {
				p := []rune(pair)
				base := glyphs[p[1]]
				mark := strings.Split(f[base.width%2], "/")
				y := 1 - len(mark) // eine Reihe Abstand über Kleinbuchstaben
				for _, d := range base.dots {
					if d[1] < 2 {
						y = -2
					}
				}
				if below {
					y = 7
				}
				g := &dotGlyph{base.width, append([][2]int(nil), base.dots...)}
				g.draw(mark, (base.width-len(mark[0]))/2, y)
				glyphs[p[0]] = g
			}
		}
	}
	dotTable("accents", compose(false))
	dotTable("tails", compose(true))
	dotTable("icons", func(name string, rows []string) {
		c := rune(0xe000 + len(icons)/2)
		glyphs[c] = newDotGlyph(rows, -2)
		icons = append(icons, "/*"+name+"*/", string(c))
	})
	return glyphs, icons
}

// In Code belegt ein Zeichen sechs Punktabstände, ein Han-Zeichen der
// vorhandenen Schnitte genau zwölf. Breitere Sonderzeichen und Symbole
// überlassen wir der nächsten Schrift, damit sie keine Nachbarn überdecken.
func monoGlyphs(glyphs map[rune]*dotGlyph) map[rune]*dotGlyph {
	mono := make(map[rune]*dotGlyph)
	for c, g := range glyphs {
		if g.width > 5 {
			continue
		}
		cell := &dotGlyph{width: 5, dots: slices.Clone(g.dots)}
		for i := range cell.dots {
			cell.dots[i][0] += (5 - g.width) / 2
		}
		mono[c] = cell
	}
	return mono
}

// dotFont baut aus den Punkten eine WOFF-Schrift, jeder Punkt ist ein Quadrat.
// Ein Punktabstand ist ein Zehntel der Schriftgröße: Bei 20px liegen die Punkte
// genau 2px auseinander und damit scharf auf dem Pixelraster. note ist der
// Urheber- und Lizenzhinweis in der Schrift oder leer.
func dotFont(family, note string, glyphs map[rune]*dotGlyph) []byte {
	const pitch, size, em, up, down = 100, 75, 1000, 900, 200
	be := binary.BigEndian
	put := func(b []byte, vals ...int) []byte { // 16-Bit-Werte
		for _, v := range vals {
			b = be.AppendUint16(b, uint16(v))
		}
		return b
	}
	put32 := func(b []byte, vals ...int) []byte {
		for _, v := range vals {
			b = be.AppendUint32(b, uint32(v))
		}
		return b
	}
	pad := func(b []byte) []byte { return append(b, make([]byte, -len(b)&3)...) }

	// Umrisse. Zeichen 0 steht für "fehlt" und bleibt leer.
	var glyf, loca, hmtx []byte
	most, widest := 0, 0
	outline := func(g *dotGlyph) {
		loca = put32(loca, len(glyf))
		most, widest = max(most, len(g.dots)), max(widest, (g.width+1)*pitch)
		var ends, flags, xs, ys []byte
		// Ein Schritt auf einer Achse. Kurze brauchen nur ein Byte, keiner gar keines.
		move := func(list []byte, d int, short, sign byte) ([]byte, byte) {
			switch {
			case d == 0:
				return list, sign
			case d > 0 && d < 256:
				return append(list, byte(d)), short | sign
			case d < 0 && d > -256:
				return append(list, byte(-d)), short
			}
			return put(list, d), 0
		}
		left, bottom, right, top, px, py := em, em, -em, -em, 0, 0
		for i, d := range g.dots {
			x, y := d[0]*pitch, (6-d[1])*pitch
			left, bottom, right, top = min(left, x), min(bottom, y), max(right, x+size), max(top, y+size)
			ends = put(ends, 4*i+3)
			for _, step := range [][2]int{{x - px, y - py}, {0, size}, {size, 0}, {0, -size}} {
				var h, v byte
				xs, h = move(xs, step[0], 2, 16)
				ys, v = move(ys, step[1], 4, 32)
				flags = append(flags, 1|h|v) // lauter Eckpunkte
			}
			px, py = x+size, y
		}
		if len(g.dots) == 0 {
			hmtx = put(hmtx, (g.width+1)*pitch, 0)
			return
		}
		hmtx = put(hmtx, (g.width+1)*pitch, left)
		glyf = put(append(put(glyf, len(g.dots), left, bottom, right, top), ends...), 0)
		glyf = pad(slices.Concat(glyf, flags, xs, ys))
	}
	var chars []rune
	for c := range glyphs {
		chars = append(chars, c)
	}
	sort.Slice(chars, func(i, j int) bool { return chars[i] < chars[j] })
	outline(&dotGlyph{width: 4})
	for _, c := range chars {
		outline(glyphs[c])
	}
	loca = put32(loca, len(glyf))

	// Zuordnung von Unicode zu Zeichennummern in zusammenhängenden Abschnitten.
	var from, to, delta []byte
	segs := 1
	for i := 0; i < len(chars); segs++ {
		j := i
		for j+1 < len(chars) && chars[j+1] == chars[j]+1 {
			j++
		}
		from, to, delta = put(from, int(chars[i])), put(to, int(chars[j])), put(delta, i+1-int(chars[i]))
		i = j + 1
	}
	exp := bits.Len(uint(segs)) - 1
	cmap := put(nil, 0, 1, 3, 1, 0, 12, 4, 16+8*segs, 0, 2*segs, 2<<exp, exp, 2*segs-2<<exp)
	cmap = put(append(cmap, to...), 0xffff, 0)
	cmap = put(append(cmap, from...), 0xffff)
	cmap = append(put(append(cmap, delta...), 1), make([]byte, 2*segs)...)

	names := []struct {
		id   int
		text string
	}{{1, family}, {2, "Regular"}, {4, family}, {6, family}}
	if note != "" {
		names = append(names, names[3])
		copy(names[1:], names) // die Kennungen müssen aufsteigen
		names[0].id, names[0].text = 0, note
	}
	name, text := put(nil, 0, len(names), 6+12*len(names)), []byte(nil)
	for _, n := range names {
		name = put(name, 3, 1, 0x409, n.id, 2*len(n.text), len(text))
		for _, c := range n.text {
			text = put(text, int(c))
		}
	}

	// Feste Felder laut OpenType-Spezifikation, in der Reihenfolge der Kennungen.
	tables := []struct {
		tag  string
		data []byte
	}{
		{"OS/2", put(nil, 4, 6*pitch, 400, 5, 0, 650, 600, 0, 75, 650, 600, 0, 350, 50, 300, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
			0, 0, 0, 0, 0x40, 0x20, 0xffff, up, -down, 0, up, down, 0, 0, 0, 0, 5*pitch, 7*pitch, 0, 32, 1)},
		{"cmap", cmap},
		{"gasp", put(nil, 1, 1, 0xffff, 0xa)}, // glätten, aber nicht verschieben
		{"glyf", glyf},
		{"head", put(nil, 1, 0, 1, 0, 0, 0, 0x5f0f, 0x3cf5, 3, em, 0, 0, 0, 0, 0, 0, 0, 0, 0, -down, widest, up, 0, 8, 2, 1, 0)},
		{"hhea", put(nil, 1, 0, up, -down, 0, widest, 0, 0, widest, 1, 0, 0, 0, 0, 0, 0, 0, len(chars)+1)},
		{"hmtx", hmtx},
		{"loca", loca},
		{"maxp", put(nil, 1, 0, len(chars)+1, 4*most, most, 0, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0)},
		{"name", append(name, text...)},
		{"post", put(nil, 3, 0, 0, 0, -100, 50, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)},
	}

	// Prüfsummen beziehen sich auf die ausgepackte TrueType-Datei.
	sum := func(b []byte) (n uint32) {
		for b = pad(b); len(b) > 0; b = b[4:] {
			n += be.Uint32(b)
		}
		return n
	}
	n, sums := len(tables), []int(nil)
	exp = bits.Len(uint(n)) - 1
	dir := put(nil, 1, 0, n, 16<<exp, exp, 16*n-16<<exp)
	at, total := 12+16*n, uint32(0)
	for _, t := range tables {
		s := sum(t.data)
		sums = append(sums, int(s))
		dir = put32(append(dir, t.tag...), int(s), at, len(t.data))
		at += len(pad(t.data))
		total += s
	}
	be.PutUint32(tables[4].data[8:], 0xb1b0afba-total-sum(dir))

	var index, body []byte
	for i, t := range tables {
		var z bytes.Buffer
		w, _ := zlib.NewWriterLevel(&z, zlib.BestCompression)
		w.Write(t.data)
		w.Close()
		packed := z.Bytes()
		if len(packed) >= len(t.data) {
			packed = t.data
		}
		index = put32(append(index, t.tag...), 44+20*n+len(body), len(packed), len(t.data), sums[i])
		body = pad(append(body, packed...))
	}
	out := put32([]byte("wOFF"), 0x10000, 44+len(index)+len(body))
	out = put32(put(out, n, 0), at, 0, 0, 0, 0, 0, 0)
	return append(append(out, index...), body...)
}
