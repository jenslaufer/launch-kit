package branding

import (
	"math"
	"regexp"
	"strconv"
	"strings"
)

// rgb holds sRGB channels in 0..1.
type rgb struct{ r, g, b float64 }

var (
	hexRe   = regexp.MustCompile(`^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)
	funcRe  = regexp.MustCompile(`^(rgb|rgba|hsl|hsla|oklch)\(\s*([^()]*)\)$`)
	numRe   = regexp.MustCompile(`^-?(\d+(\.\d+)?|\.\d+)(%|deg)?$`)
	splitRe = regexp.MustCompile(`[\s,/]+`)
)

// parseColor accepts hex, rgb(), hsl() and oklch() with numeric arguments
// (comma or space syntax, optional alpha). Anything else is rejected.
func parseColor(v string) (rgb, bool) {
	v = strings.TrimSpace(v)
	if m := hexRe.FindStringSubmatch(v); m != nil {
		h := m[1]
		if len(h) == 3 {
			h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
		}
		n, _ := strconv.ParseUint(h, 16, 32)
		return rgb{float64(n>>16&0xff) / 255, float64(n>>8&0xff) / 255, float64(n&0xff) / 255}, true
	}
	m := funcRe.FindStringSubmatch(strings.ToLower(v))
	if m == nil {
		return rgb{}, false
	}
	parts := splitRe.Split(strings.TrimSpace(m[2]), -1)
	if len(parts) != 3 && len(parts) != 4 {
		return rgb{}, false
	}
	var n [3]float64
	var pct [3]bool
	for i, p := range parts {
		if !numRe.MatchString(p) {
			return rgb{}, false
		}
		if i < 3 {
			pct[i] = strings.HasSuffix(p, "%")
			n[i], _ = strconv.ParseFloat(strings.TrimRight(p, "%deg"), 64)
		}
	}
	switch m[1] {
	case "rgb", "rgba":
		ch := func(i int) float64 {
			if pct[i] {
				return clamp(n[i] / 100)
			}
			return clamp(n[i] / 255)
		}
		return rgb{ch(0), ch(1), ch(2)}, true
	case "hsl", "hsla":
		return hslToRGB(n[0], n[1]/100, n[2]/100), true
	default: // oklch
		l := n[0]
		if pct[0] {
			l /= 100
		}
		c := n[1]
		if pct[1] {
			c = c / 100 * 0.4
		}
		return oklchToRGB(l, c, n[2]), true
	}
}

func clamp(x float64) float64 { return math.Max(0, math.Min(1, x)) }

func hslToRGB(h, s, l float64) rgb {
	h = math.Mod(math.Mod(h, 360)+360, 360)
	f := func(n float64) float64 {
		k := math.Mod(n+h/30, 12)
		a := s * math.Min(l, 1-l)
		return l - a*math.Max(-1, math.Min(math.Min(k-3, 9-k), 1))
	}
	return rgb{f(0), f(8), f(4)}
}

func oklchToRGB(l, c, h float64) rgb {
	a, b := c*math.Cos(h*math.Pi/180), c*math.Sin(h*math.Pi/180)
	l_ := math.Pow(l+0.3963377774*a+0.2158037573*b, 3)
	m_ := math.Pow(l-0.1055613458*a-0.0638541728*b, 3)
	s_ := math.Pow(l-0.0894841775*a-1.2914855480*b, 3)
	lin := rgb{
		4.0767416621*l_ - 3.3077115913*m_ + 0.2309699292*s_,
		-1.2684380046*l_ + 2.6097574011*m_ - 0.3413193965*s_,
		-0.0041960863*l_ - 0.7034186147*m_ + 1.7076147010*s_,
	}
	enc := func(x float64) float64 {
		x = clamp(x)
		if x <= 0.0031308 {
			return 12.92 * x
		}
		return 1.055*math.Pow(x, 1/2.4) - 0.055
	}
	return rgb{enc(lin.r), enc(lin.g), enc(lin.b)}
}

// luminance is the WCAG relative luminance.
func luminance(c rgb) float64 {
	lin := func(x float64) float64 {
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(c.r) + 0.7152*lin(c.g) + 0.0722*lin(c.b)
}

const (
	lightOnPrimary = "#ffffff"
	darkOnPrimary  = "#111215"
)

// OnPrimary returns the text color with the higher contrast on color.
func OnPrimary(color string) string {
	c, ok := parseColor(color)
	if !ok {
		return lightOnPrimary
	}
	l := luminance(c)
	darkL := luminance(rgb{0x11 / 255.0, 0x12 / 255.0, 0x15 / 255.0})
	if (1.05)/(l+0.05) >= (l+0.05)/(darkL+0.05) {
		return lightOnPrimary
	}
	return darkOnPrimary
}

// contrastRatio is the WCAG contrast between two colors; unparsable input
// counts as no contrast.
func contrastRatio(a, b string) float64 {
	ca, okA := parseColor(a)
	cb, okB := parseColor(b)
	if !okA || !okB {
		return 1
	}
	la, lb := luminance(ca), luminance(cb)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}
