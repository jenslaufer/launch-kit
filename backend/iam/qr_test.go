package iam

import (
	"strings"
	"testing"
)

// moduleAt reads a module of q, row y, column x.
func moduleAt(q *qrCode, x, y int) bool { return q.modules[y][x] }

func TestQREncodePicksSmallestVersion(t *testing.T) {
	for _, tc := range []struct {
		n       int
		version int
	}{
		{1, 1}, {14, 1}, {15, 2}, {26, 2}, {27, 3}, {150, 8}, {180, 9}, {213, 10},
	} {
		q, err := encodeQR([]byte(strings.Repeat("a", tc.n)))
		if err != nil {
			t.Fatalf("%d bytes: %v", tc.n, err)
		}
		if q.version != tc.version {
			t.Errorf("%d bytes: version = %d, want %d (byte mode, ECC M)", tc.n, q.version, tc.version)
		}
		if q.size != 17+4*tc.version {
			t.Errorf("version %d: size = %d", tc.version, q.size)
		}
	}
}

func TestQREncodeRejectsTooLongInput(t *testing.T) {
	if _, err := encodeQR(make([]byte, 3000)); err == nil {
		t.Fatal("3000 bytes encoded; want an error (beyond version 40-M)")
	}
}

// The three finder patterns sit in the corners: a dark 7x7 ring, a light
// ring, a dark 3x3 core, and a light separator around them.
func TestQRHasFinderPatternsAndTimingLines(t *testing.T) {
	q, err := encodeQR([]byte("otpauth://totp/Acme:alice@example.com?secret=JBSWY3DPEHPK3PXP&issuer=Acme"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][2]int{{0, 0}, {q.size - 7, 0}, {0, q.size - 7}} {
		for dy := 0; dy < 7; dy++ {
			for dx := 0; dx < 7; dx++ {
				ring := dx == 0 || dy == 0 || dx == 6 || dy == 6
				core := dx >= 2 && dx <= 4 && dy >= 2 && dy <= 4
				if want := ring || core; moduleAt(q, c[0]+dx, c[1]+dy) != want {
					t.Fatalf("finder at %v: module (%d,%d) = %v, want %v", c, dx, dy, !want, want)
				}
			}
		}
	}
	for i := 8; i < q.size-8; i++ {
		if moduleAt(q, i, 6) != (i%2 == 0) || moduleAt(q, 6, i) != (i%2 == 0) {
			t.Fatalf("timing pattern broken at %d", i)
		}
	}
	// The dark module next to the lower-left finder is always set.
	if !moduleAt(q, 8, q.size-8) {
		t.Error("dark module missing")
	}
}

// Both copies of the 15 format bits must agree, and they must decode to ECC
// level M with a valid BCH code.
func TestQRFormatBitsAreConsistent(t *testing.T) {
	q, err := encodeQR([]byte("hello"))
	if err != nil {
		t.Fatal(err)
	}
	var a, b int
	bit := func(v bool) int {
		if v {
			return 1
		}
		return 0
	}
	for i := 0; i <= 5; i++ {
		a |= bit(moduleAt(q, 8, i)) << i
	}
	a |= bit(moduleAt(q, 8, 7)) << 6
	a |= bit(moduleAt(q, 8, 8)) << 7
	a |= bit(moduleAt(q, 7, 8)) << 8
	for i := 9; i < 15; i++ {
		a |= bit(moduleAt(q, 14-i, 8)) << i
	}
	for i := 0; i < 8; i++ {
		b |= bit(moduleAt(q, q.size-1-i, 8)) << i
	}
	for i := 8; i < 15; i++ {
		b |= bit(moduleAt(q, 8, q.size-15+i)) << i
	}
	if a != b {
		t.Fatalf("format copies differ: %015b vs %015b", a, b)
	}
	data := (a ^ 0x5412) >> 10
	if ecl := data >> 3; ecl != 0 {
		t.Errorf("ECC level bits = %02b, want 00 (M)", ecl)
	}
	if want := formatBits(data>>3, data&7); want != a {
		t.Errorf("format bits %015b, want BCH-coded %015b", a, want)
	}
}

func TestQRSVGIsSelfContained(t *testing.T) {
	svg, err := qrSVG("otpauth://totp/Acme:alice@example.com?secret=JBSWY3DPEHPK3PXP")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(svg, "<svg ") || !strings.HasSuffix(svg, "</svg>") {
		t.Fatalf("not an svg element: %.80s", svg)
	}
	// No external resource, no script, and not the secret as text: the
	// modules carry it.
	for _, bad := range []string{"http", "<script", "href", "otpauth", "JBSWY3DP"} {
		if strings.Contains(svg, bad) {
			t.Errorf("svg contains %q", bad)
		}
	}
	if !strings.Contains(svg, `role="img"`) {
		t.Error("svg lacks role=img for screen readers")
	}
}
