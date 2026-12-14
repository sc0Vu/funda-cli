// Command sitetheme writes the website's light stylesheets from its dark
// ones: site/styles.css -> site/styles-light.css and
// site/watch-editor.css -> site/watch-editor-light.css.
//
// Every colour keeps its hue and saturation and gets its lightness
// inverted, so text/background contrast carries over (dark panels turn
// light, lime text turns dark green). Black shadows stay black, softer.
// The pages load the light files for "prefers-color-scheme: light" or the
// Light choice (site/theme.js). Run after editing the dark CSS:
//
//	go run ./scripts/sitetheme
//
// TestGeneratedUpToDate fails when the light files are stale.
package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// pairs are the dark stylesheets and their generated light versions.
var pairs = [][2]string{
	{"styles.css", "styles-light.css"},
	{"watch-editor.css", "watch-editor-light.css"},
}

func main() {
	dir := "site"
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	for _, p := range pairs {
		b, err := os.ReadFile(filepath.Join(dir, p[0]))
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := os.WriteFile(filepath.Join(dir, p[1]), []byte(Light(string(b), p[0])), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
}

var colorRE = regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|rgba?\([^)]*\)`)

// keywordRE finds the colour keywords used as values.
var keywordRE = regexp.MustCompile(`:(white|black)([;}])`)

// Light returns css with every colour turned to its light-theme value.
func Light(css, from string) string {
	css = keywordRE.ReplaceAllStringFunc(css, func(m string) string {
		hex := map[string]string{"white": "#ffffff", "black": "#000000"}
		k := keywordRE.FindStringSubmatch(m)
		return ":" + hex[k[1]] + k[2]
	})
	out := colorRE.ReplaceAllStringFunc(css, func(c string) string {
		r, g, b, a, ok := parse(c)
		if !ok {
			return c
		}
		return format(invert(r, g, b, a))
	})
	out = strings.ReplaceAll(out, "color-scheme:dark", "color-scheme:light")
	return "/* Generated from " + from + " by scripts/sitetheme; do not edit. */\n" + out
}

func parse(c string) (r, g, b, a float64, ok bool) {
	a = 1
	if strings.HasPrefix(c, "#") {
		h := c[1:]
		if len(h) == 3 || len(h) == 4 {
			var e strings.Builder
			for _, ch := range h {
				e.WriteString(string(ch) + string(ch))
			}
			h = e.String()
		}
		if len(h) != 6 && len(h) != 8 {
			return 0, 0, 0, 0, false
		}
		v := func(i int) float64 { n, _ := strconv.ParseUint(h[i:i+2], 16, 8); return float64(n) / 255 }
		r, g, b = v(0), v(2), v(4)
		if len(h) == 8 {
			a = v(6)
		}
		return r, g, b, a, true
	}
	inner := c[strings.Index(c, "(")+1 : len(c)-1]
	parts := strings.Split(inner, ",")
	if len(parts) < 3 {
		return 0, 0, 0, 0, false
	}
	f := func(s string) float64 { n, _ := strconv.ParseFloat(strings.TrimSpace(s), 64); return n }
	r, g, b = f(parts[0])/255, f(parts[1])/255, f(parts[2])/255
	if len(parts) == 4 {
		a = f(parts[3])
	}
	return r, g, b, a, true
}

func invert(r, g, b, a float64) (float64, float64, float64, float64) {
	h, s, l := toHSL(r, g, b)
	if s < 0.05 && l < 0.02 && a < 1 { // black shadow or scrim: keep, softer
		return 0, 0, 0, a * 0.4
	}
	l = 1 - l
	if s > 0.35 && l < 0.5 { // vivid accents as text on white: a bit darker
		l *= 0.85
	}
	r, g, b = toRGB(h, s, l)
	return r, g, b, a
}

func format(r, g, b, a float64) string {
	c := func(v float64) int { return int(math.Round(math.Max(0, math.Min(1, v)) * 255)) }
	if a >= 0.999 {
		return fmt.Sprintf("#%02x%02x%02x", c(r), c(g), c(b))
	}
	return fmt.Sprintf("#%02x%02x%02x%02x", c(r), c(g), c(b), c(a))
}

func toHSL(r, g, b float64) (h, s, l float64) {
	maxV, minV := math.Max(r, math.Max(g, b)), math.Min(r, math.Min(g, b))
	l = (maxV + minV) / 2
	if maxV == minV {
		return 0, 0, l
	}
	d := maxV - minV
	if l > 0.5 {
		s = d / (2 - maxV - minV)
	} else {
		s = d / (maxV + minV)
	}
	switch maxV {
	case r:
		h = (g - b) / d
		if g < b {
			h += 6
		}
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	return h / 6, s, l
}

func toRGB(h, s, l float64) (r, g, b float64) {
	if s == 0 {
		return l, l, l
	}
	var q float64
	if l < 0.5 {
		q = l * (1 + s)
	} else {
		q = l + s - l*s
	}
	p := 2*l - q
	hue := func(t float64) float64 {
		if t < 0 {
			t++
		}
		if t > 1 {
			t--
		}
		switch {
		case t < 1.0/6:
			return p + (q-p)*6*t
		case t < 0.5:
			return q
		case t < 2.0/3:
			return p + (q-p)*(2.0/3-t)*6
		}
		return p
	}
	return hue(h + 1.0/3), hue(h), hue(h - 1.0/3)
}
