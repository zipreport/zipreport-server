// SPDX-License-Identifier: MIT

package main

import (
	"image"
	"image/color"
	"testing"
)

func TestFoundAndBookChecks(t *testing.T) {
	d := document{
		pages: []string{
			"cover\n", "Chapter 01\n\nChapter 01 A b.\ntext Call001 more\n\nNote001 x\nPage 2 of 4\n",
			"Chapter 01\n\ntext Call002\nPage 3 of 4\n", "Chapter 02\n\nend\nChapter 02 C d.\nNote002 y\nPage 4 of 4\n",
		},
		words: parseBBox(`<page width="595"><word xMin="1" yMin="72.0" xMax="21" yMax="82">x</word></page><page n="2">` +
			`<word xMin="1" yMin="30" xMax="21" yMax="82"><word xMin="1" yMin="72" xMax="21" yMax="82"></page><page n="3"><word xMin="1" yMin="144.0" xMax="21" yMax="82"></page>`),
		sizes: [][2]float64{{210, 297}, {210, 297}, {297, 210}, {210, 297}},
	}
	follows := assertion{Type: "header_follows", From: 2, Regex: `^(Chapter \d\d) \w+ \w+\.$`, Second: `(Chapter \d\d)`, Min: 3}
	numbers := assertion{Type: "page_numbers", From: 2, Regex: `Page (\d+) of (\d+)`}
	for name, tt := range map[string]struct {
		a    assertion
		want bool
	}{
		"text":            {assertion{Type: "found_text", Find: "Call001", Regex: "Note001"}, true},
		"text missing":    {assertion{Type: "found_text", Find: "Call002", Regex: "Note002"}, false},
		"text not":        {assertion{Type: "found_text", Find: "Call002", Regex: "Note002", Not: true}, true},
		"text not found":  {assertion{Type: "found_text", Find: "nothing", Regex: "x", Not: true}, false},
		"offset":          {assertion{Type: "found_text", Find: "Call002", Offset: -1, Regex: "Call001"}, true},
		"offset too far":  {assertion{Type: "found_text", Find: "Call002", Offset: 9, Regex: "x"}, false},
		"size":            {assertion{Type: "found_size", Find: "Call002", MM: []float64{297, 210}}, true},
		"wrong size":      {assertion{Type: "found_size", Find: "Call001", MM: []float64{297, 210}}, false},
		"odd":             {assertion{Type: "found_odd", Find: "Call002"}, true},
		"even":            {assertion{Type: "found_odd", Find: "Call001"}, false},
		"boxes":           {assertion{Type: "found_boxes", Find: "Call001", Entries: []string{"Note001"}}, true},
		"boxes missing":   {assertion{Type: "found_boxes", Find: "Call001", Entries: []string{"Note001", "Note002"}}, false},
		"pairs apart":     {assertion{Type: "pairs_on_same_page", Regex: `Call(\d+)`, Second: `Note(\d+)`, Min: 2}, false},
		"pairs":           {assertion{Type: "pairs_on_same_page", Regex: `Call(001)`, Second: `Note(\d+)`, Min: 1}, true},
		"too few pairs":   {assertion{Type: "pairs_on_same_page", Regex: `Call(001)`, Second: `Note(\d+)`, Min: 2}, false},
		"note in text":    {assertion{Type: "pairs_on_same_page", Regex: `text (Call001)`, Second: `(Note001)`, Min: 1}, false},
		"top":             {assertion{Type: "found_top", Find: "Call001", MM: []float64{22, 27}}, true},
		"top too low":     {assertion{Type: "found_top", Find: "Call002", MM: []float64{22, 27}}, false},
		"header follows":  {follows, true},
		"numbers":         {numbers, true},
		"numbers on page": {assertion{Type: "page_numbers", From: 1, Regex: numbers.Regex}, false},
	} {
		if ok, detail := check(tt.a, d); ok != tt.want {
			t.Errorf("%s: %v (%s)", name, ok, detail)
		}
	}
	d.pages[2] = "text without a header\nPage 7 of 4\n"
	for _, a := range []assertion{follows, numbers} {
		if ok, _ := check(a, d); ok {
			t.Errorf("%s passes on a wrong page", a.Type)
		}
	}
}

func TestInlineNoteIsNoFootnote(t *testing.T) {
	a := assertion{Type: "pairs_on_same_page", Regex: `Call(\d+)`, Second: `Note(\d+)`, Min: 1}
	for text, want := range map[string]bool{"Call001Note001 x": false, "Call001 Note001 x": false, "Call0011 text\nNote001 x": false, "Call001 text\n1. Note001 x": true} {
		if ok, detail := check(a, document{pages: []string{text}}); ok != want {
			t.Errorf("%q: %v (%s)", text, ok, detail)
		}
	}
}

func TestPagedJSCasesRunOnChromiumOnly(t *testing.T) {
	cases, err := loadCases(&options{dir: ".."})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		pagedjs := c.PagedJS || c.Name == "toc-pagedjs"
		if !c.runsOn(lane{Name: "chromium"}) || c.runsOn(lane{Name: "zchromium"}) == pagedjs {
			t.Errorf("%s: wrong lanes %v", c.Name, c.Lanes)
		}
	}
}

func TestWordColorAndReferenceChecks(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 96, 96)) // one inch
	for x := range 48 {
		for y := range 96 {
			img.Set(x, y, color.RGBA{R: 200, A: 255})
		}
	}
	d := document{
		pages: []string{"start see page iv.", "two", "three", "four end 4"},
		sizes: make([][2]float64, 4),
		words: parseBBox(`<page width="72"><word xMin="0" yMin="0" xMax="72" yMax="72">A&amp;B</word></page>`),
		image: func(int) (image.Image, error) { return img, nil },
	}
	word := assertion{Type: "found_word", Find: "start", Regex: "^A&B$", MM: []float64{12, 12, 13, 13}}
	off := word
	off.MM = []float64{0, 0, 12, 12}
	red := assertion{Type: "found_color", Find: "start", Color: "c80000", Share: 0.9, MM: []float64{0, 0, 12, 25}}
	half := red
	half.MM = []float64{0, 0, 25.4, 25.4}
	ref := assertion{Type: "reference", Regex: `see page (\w+)`, Second: "end"}
	wrong := assertion{Type: "reference", Regex: `see page (\w+)`, Second: "two"}
	for name, tt := range map[string]struct {
		a    assertion
		want bool
	}{
		"word": {word, true}, "word elsewhere": {off, false}, "color": {red, true}, "height": {assertion{Type: "found_height", Find: "start", Regex: "A", Min: 25}, true},
		"too low": {assertion{Type: "found_height", Find: "start", Regex: "A", Min: 26}, false}, "half the color": {half, false},
		"reference": {ref, true}, "wrong reference": {wrong, false},
		"all": {assertion{Type: "all", All: []assertion{word, red}}, true}, "not all": {assertion{Type: "all", All: []assertion{word, half}}, false},
		"empty all": {assertion{Type: "all"}, false},
	} {
		if ok, detail := check(tt.a, d); ok != tt.want {
			t.Errorf("%s: %v (%s)", name, ok, detail)
		}
	}
	for s, want := range map[string]int{"12": 12, "iv": 4, "XIX": 19, "what": -1} {
		if got := number(s); got != want {
			t.Errorf("number(%q) = %d, want %d", s, got, want)
		}
	}
}
