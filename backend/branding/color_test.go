package branding

import "testing"

func TestOnPrimaryContrast(t *testing.T) {
	cases := map[string]string{
		"#1d1f24":              "#ffffff",
		"#facc15":              "#111215",
		"#fff":                 "#111215",
		"oklch(0.95 0.05 100)": "#111215",
		"oklch(55% 0.2 260)":   "#ffffff",
		"hsl(220 80% 30%)":     "#ffffff",
		"hsl(50, 100%, 70%)":   "#111215",
		"rgb(15 107 92)":       "#ffffff",
		"rgb(250, 240, 200)":   "#111215",
	}
	for in, want := range cases {
		if got := OnPrimary(in); got != want {
			t.Errorf("OnPrimary(%s) = %s, want %s", in, got, want)
		}
	}
}
