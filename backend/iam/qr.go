package iam

import (
	"errors"
	"fmt"
	"strings"
)

// A small QR code encoder (ISO/IEC 18004): byte mode, error correction level
// M, versions 1 to 40, mask chosen by the standard's penalty rules. It renders
// the otpauth URI of the TOTP enrollment page as inline SVG, so the page needs
// no CDN and no dependency. The structure follows Project Nayuki's reference
// implementation (MIT).

type qrCode struct {
	version, size int
	modules       [][]bool // [y][x], true = dark
	isFunction    [][]bool
}

// Level M tables, indexed by version (index 0 unused).
var (
	qrECCPerBlock = [41]int{-1, 10, 16, 26, 18, 24, 16, 18, 22, 22, 26, 30, 22, 22, 24, 24, 28, 28, 26, 26, 26, 26, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28}
	qrNumBlocks   = [41]int{-1, 1, 1, 1, 2, 2, 4, 4, 4, 5, 5, 5, 8, 9, 9, 10, 10, 11, 13, 14, 16, 17, 17, 18, 20, 21, 23, 25, 26, 28, 29, 31, 33, 35, 37, 38, 40, 43, 45, 47, 49}
)

const qrECLevelM = 0 // format bits of level M

var errQRTooLong = errors.New("qr: data too long")

// qrSVG renders text as an SVG QR code with a four-module quiet zone, dark on
// white whatever the page theme, so every scanner reads it.
func qrSVG(text string) (string, error) {
	q, err := encodeQR([]byte(text))
	if err != nil {
		return "", err
	}
	const quiet = 4
	n := q.size + 2*quiet
	var b strings.Builder
	fmt.Fprintf(&b, `<svg viewBox="0 0 %d %d" width="200" height="200" role="img" aria-label="QR code" shape-rendering="crispEdges">`, n, n)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="`, n, n)
	for y := 0; y < q.size; y++ {
		for x := 0; x < q.size; x++ {
			if q.modules[y][x] {
				fmt.Fprintf(&b, "M%d,%dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}

// encodeQR encodes data in the smallest version that holds it.
func encodeQR(data []byte) (*qrCode, error) {
	version := 0
	for v := 1; v <= 40; v++ {
		if 4+qrCountBits(v)+8*len(data) <= qrDataCodewords(v)*8 {
			version = v
			break
		}
	}
	if version == 0 {
		return nil, errQRTooLong
	}
	capacity := qrDataCodewords(version) * 8

	var bits []bool
	put := func(v, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, (v>>i)&1 == 1)
		}
	}
	put(0b0100, 4) // byte mode
	put(len(data), qrCountBits(version))
	for _, c := range data {
		put(int(c), 8)
	}
	put(0, min(4, capacity-len(bits))) // terminator
	put(0, (8-len(bits)%8)%8)
	for pad := 0xEC; len(bits) < capacity; pad ^= 0xEC ^ 0x11 {
		put(pad, 8)
	}
	codewords := make([]byte, len(bits)/8)
	for i, bit := range bits {
		if bit {
			codewords[i>>3] |= 1 << (7 - i&7)
		}
	}

	q := newQRCode(version)
	q.drawFunctionPatterns()
	q.drawCodewords(qrAddECCAndInterleave(codewords, version))
	best, bestPenalty := 0, -1
	for mask := 0; mask < 8; mask++ {
		q.applyMask(mask)
		q.drawFormatBits(mask)
		if p := q.penalty(); bestPenalty < 0 || p < bestPenalty {
			best, bestPenalty = mask, p
		}
		q.applyMask(mask) // XOR undoes it
	}
	q.applyMask(best)
	q.drawFormatBits(best)
	return q, nil
}

func qrCountBits(version int) int {
	if version <= 9 {
		return 8
	}
	return 16
}

// qrRawDataModules is the number of modules left for data and ECC.
func qrRawDataModules(v int) int {
	n := (16*v+128)*v + 64
	if v >= 2 {
		align := v/7 + 2
		n -= (25*align-10)*align - 55
		if v >= 7 {
			n -= 36
		}
	}
	return n
}

func qrDataCodewords(v int) int {
	return qrRawDataModules(v)/8 - qrECCPerBlock[v]*qrNumBlocks[v]
}

// qrAddECCAndInterleave splits data into blocks, appends each block's
// Reed-Solomon ECC and interleaves the blocks.
func qrAddECCAndInterleave(data []byte, v int) []byte {
	numBlocks, eccLen := qrNumBlocks[v], qrECCPerBlock[v]
	raw := qrRawDataModules(v) / 8
	numShort := numBlocks - raw%numBlocks
	shortLen := raw / numBlocks
	div := rsDivisor(eccLen)
	blocks := make([][]byte, numBlocks)
	k := 0
	for i := range blocks {
		n := shortLen - eccLen
		if i >= numShort {
			n++
		}
		dat := append([]byte(nil), data[k:k+n]...)
		k += n
		ecc := rsRemainder(dat, div)
		if i < numShort {
			dat = append(dat, 0) // placeholder, skipped below
		}
		blocks[i] = append(dat, ecc...)
	}
	out := make([]byte, 0, raw)
	for i := range blocks[0] {
		for j, b := range blocks {
			if i != shortLen-eccLen || j >= numShort {
				out = append(out, b[i])
			}
		}
	}
	return out
}

func rsDivisor(degree int) []byte {
	result := make([]byte, degree)
	result[degree-1] = 1
	root := byte(1)
	for i := 0; i < degree; i++ {
		for j := range result {
			result[j] = gfMul(result[j], root)
			if j+1 < len(result) {
				result[j] ^= result[j+1]
			}
		}
		root = gfMul(root, 0x02)
	}
	return result
}

func rsRemainder(data, divisor []byte) []byte {
	result := make([]byte, len(divisor))
	for _, b := range data {
		factor := b ^ result[0]
		copy(result, result[1:])
		result[len(result)-1] = 0
		for i, c := range divisor {
			result[i] ^= gfMul(c, factor)
		}
	}
	return result
}

// gfMul multiplies in GF(2^8) modulo x^8 + x^4 + x^3 + x^2 + 1.
func gfMul(x, y byte) byte {
	z := 0
	for i := 7; i >= 0; i-- {
		z = (z << 1) ^ ((z >> 7) * 0x11D)
		z ^= int((y>>i)&1) * int(x)
	}
	return byte(z)
}

func newQRCode(version int) *qrCode {
	size := 17 + 4*version
	q := &qrCode{version: version, size: size, modules: make([][]bool, size), isFunction: make([][]bool, size)}
	for i := range q.modules {
		q.modules[i] = make([]bool, size)
		q.isFunction[i] = make([]bool, size)
	}
	return q
}

func (q *qrCode) setFunction(x, y int, dark bool) {
	q.modules[y][x] = dark
	q.isFunction[y][x] = true
}

func (q *qrCode) drawFunctionPatterns() {
	for i := 0; i < q.size; i++ {
		q.setFunction(6, i, i%2 == 0)
		q.setFunction(i, 6, i%2 == 0)
	}
	q.drawFinder(3, 3)
	q.drawFinder(q.size-4, 3)
	q.drawFinder(3, q.size-4)
	pos := q.alignmentPositions()
	n := len(pos)
	for i := range pos {
		for j := range pos {
			if i == 0 && j == 0 || i == 0 && j == n-1 || i == n-1 && j == 0 {
				continue // finder corners
			}
			q.drawAlignment(pos[i], pos[j])
		}
	}
	q.drawFormatBits(0) // reserve the area; the real mask comes later
	q.drawVersion()
}

func (q *qrCode) alignmentPositions() []int {
	if q.version == 1 {
		return nil
	}
	n := q.version/7 + 2
	step := (q.version*8 + n*3 + 5) / (n*4 - 4) * 2
	pos := make([]int, n)
	pos[0] = 6
	for i, p := n-1, q.size-7; i >= 1; i, p = i-1, p-step {
		pos[i] = p
	}
	return pos
}

func (q *qrCode) drawFinder(cx, cy int) {
	for dy := -4; dy <= 4; dy++ {
		for dx := -4; dx <= 4; dx++ {
			x, y := cx+dx, cy+dy
			if x < 0 || y < 0 || x >= q.size || y >= q.size {
				continue
			}
			d := max(abs(dx), abs(dy))
			q.setFunction(x, y, d != 2 && d != 4)
		}
	}
}

func (q *qrCode) drawAlignment(cx, cy int) {
	for dy := -2; dy <= 2; dy++ {
		for dx := -2; dx <= 2; dx++ {
			q.setFunction(cx+dx, cy+dy, max(abs(dx), abs(dy)) != 1)
		}
	}
}

// formatBits is the 15-bit BCH-coded format word of an ECC level and mask.
func formatBits(ecl, mask int) int {
	data := ecl<<3 | mask
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	return (data<<10 | rem) ^ 0x5412
}

func (q *qrCode) drawFormatBits(mask int) {
	bits := formatBits(qrECLevelM, mask)
	bit := func(i int) bool { return (bits>>i)&1 == 1 }
	for i := 0; i <= 5; i++ {
		q.setFunction(8, i, bit(i))
	}
	q.setFunction(8, 7, bit(6))
	q.setFunction(8, 8, bit(7))
	q.setFunction(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		q.setFunction(14-i, 8, bit(i))
	}
	for i := 0; i < 8; i++ {
		q.setFunction(q.size-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		q.setFunction(8, q.size-15+i, bit(i))
	}
	q.setFunction(8, q.size-8, true) // the dark module
}

func (q *qrCode) drawVersion() {
	if q.version < 7 {
		return
	}
	rem := q.version
	for i := 0; i < 12; i++ {
		rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
	}
	bits := q.version<<12 | rem
	for i := 0; i < 18; i++ {
		dark := (bits>>i)&1 == 1
		a, b := q.size-11+i%3, i/3
		q.setFunction(a, b, dark)
		q.setFunction(b, a, dark)
	}
}

// drawCodewords fills the data area in the zigzag order of the standard.
func (q *qrCode) drawCodewords(data []byte) {
	i := 0
	for right := q.size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < q.size; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				y := vert
				if (right+1)&2 == 0 {
					y = q.size - 1 - vert
				}
				if !q.isFunction[y][x] && i < len(data)*8 {
					q.modules[y][x] = (data[i>>3]>>(7-i&7))&1 == 1
					i++
				}
			}
		}
	}
}

func (q *qrCode) applyMask(mask int) {
	for y := 0; y < q.size; y++ {
		for x := 0; x < q.size; x++ {
			var invert bool
			switch mask {
			case 0:
				invert = (x+y)%2 == 0
			case 1:
				invert = y%2 == 0
			case 2:
				invert = x%3 == 0
			case 3:
				invert = (x+y)%3 == 0
			case 4:
				invert = (x/3+y/2)%2 == 0
			case 5:
				invert = x*y%2+x*y%3 == 0
			case 6:
				invert = (x*y%2+x*y%3)%2 == 0
			case 7:
				invert = ((x+y)%2+x*y%3)%2 == 0
			}
			if invert && !q.isFunction[y][x] {
				q.modules[y][x] = !q.modules[y][x]
			}
		}
	}
}

// penalty scores the symbol by the four rules of ISO/IEC 18004 §7.8.3.
func (q *qrCode) penalty() int {
	p := 0
	line := func(get func(i int) bool) {
		run := 1
		for i := 1; i <= q.size; i++ {
			if i < q.size && get(i) == get(i-1) {
				run++
				continue
			}
			if run >= 5 {
				p += run - 2 // rule 1
			}
			run = 1
		}
		// Rule 3: 1:1:3:1:1 finder-like pattern with four light modules on
		// one side.
		pattern := []bool{true, false, true, true, true, false, true}
		for i := 0; i+7 <= q.size; i++ {
			match := true
			for k, want := range pattern {
				if get(i+k) != want {
					match = false
					break
				}
			}
			if !match {
				continue
			}
			lightBefore, lightAfter := true, true
			for k := 1; k <= 4; k++ {
				lightBefore = lightBefore && (i-k < 0 || !get(i-k))
				lightAfter = lightAfter && (i+6+k >= q.size || !get(i+6+k))
			}
			if lightBefore || lightAfter {
				p += 40
			}
		}
	}
	dark := 0
	for y := 0; y < q.size; y++ {
		line(func(i int) bool { return q.modules[y][i] })
		line(func(i int) bool { return q.modules[i][y] })
		for x := 0; x < q.size; x++ {
			if q.modules[y][x] {
				dark++
			}
			if x+1 < q.size && y+1 < q.size {
				c := q.modules[y][x]
				if c == q.modules[y][x+1] && c == q.modules[y+1][x] && c == q.modules[y+1][x+1] {
					p += 3 // rule 2
				}
			}
		}
	}
	total := q.size * q.size
	k := (abs(dark*20-total*10)+total-1)/total - 1 // rule 4
	return p + k*10
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
