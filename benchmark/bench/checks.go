// SPDX-License-Identifier: MIT

package main

// The quality checks work on text already extracted by poppler, so that their tests need no PDF.

import (
	"fmt"
	"html"
	"image"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// assertion is one paged-media expectation of a case, written from the CSS specifications.
type assertion struct {
	Type    string      `json:"type"`
	Page    int         `json:"page,omitempty"`
	From    int         `json:"from,omitempty"`
	TocPage int         `json:"toc_page,omitempty"`
	Min     int         `json:"min,omitempty"`
	Max     int         `json:"max,omitempty"`
	Regex   string      `json:"regex,omitempty"`
	MM      []float64   `json:"mm,omitempty"`
	Entries []string    `json:"entries,omitempty"`
	Feature string      `json:"feature,omitempty"` // what the report calls the check
	Find    string      `json:"find,omitempty"`    // the first page that matches is the page to check
	Offset  int         `json:"offset,omitempty"`  // pages after that page
	Area    string      `json:"area,omitempty"`    // "top" or "bottom": only the first or last lines
	Not     bool        `json:"not,omitempty"`     // the text must be missing
	Second  string      `json:"second,omitempty"`
	Color   string      `json:"color,omitempty"` // rrggbb
	Share   float64     `json:"share,omitempty"` // the least part of the area with this colour
	All     []assertion `json:"all,omitempty"`
}

// document is what the checks see of a PDF.
type document struct {
	pages []string     // pdftotext -layout, one per page
	sizes [][2]float64 // page boxes in mm, from pdfinfo
	words [][]word     // from pdftotext -bbox
	image func(page int) (image.Image, error)
}

const (
	sizeToleranceMM = 2
	headerLines     = 6 // a running header is among the first lines of a page
)

func parsePdftotext(out string) []string {
	pages := strings.Split(out, "\f")
	if len(pages) > 0 && pages[len(pages)-1] == "" {
		pages = pages[:len(pages)-1]
	}
	return pages
}

var pdfinfoSize = regexp.MustCompile(`(?m)^Page\s+\d+\s+size:\s+([0-9.]+) x ([0-9.]+) pts`)

func parsePdfinfo(out string) [][2]float64 {
	var sizes [][2]float64
	for _, m := range pdfinfoSize.FindAllStringSubmatch(out, -1) {
		w, _ := strconv.ParseFloat(m[1], 64)
		h, _ := strconv.ParseFloat(m[2], 64)
		sizes = append(sizes, [2]float64{w / 72 * 25.4, h / 72 * 25.4})
	}
	return sizes
}

var bboxWord = regexp.MustCompile(`<word xMin="([-0-9.]+)" yMin="([-0-9.]+)" xMax="([-0-9.]+)" yMax="([-0-9.]+)">([^<]*)`)

type word struct {
	box  [4]float64 // left, top, right, bottom in mm
	text string
}

func parseBBox(out string) [][]word {
	var pages [][]word
	for _, page := range strings.Split(out, "<page ")[1:] {
		var found []word
		for _, m := range bboxWord.FindAllStringSubmatch(page, -1) {
			w := word{text: html.UnescapeString(m[5])}
			for i := range w.box {
				v, _ := strconv.ParseFloat(m[i+1], 64)
				w.box[i] = v / 72 * 25.4
			}
			found = append(found, w)
		}
		pages = append(pages, found)
	}
	return pages
}

// unembeddedFonts lists the fonts pdffonts reports without their data.
func unembeddedFonts(out string) []string {
	var missing []string
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i, line := range lines {
		f := strings.Fields(line)
		// name, type (may hold spaces), encoding, emb, sub, uni, object, generation
		if i < 2 || len(f) < 7 {
			continue
		}
		if f[len(f)-5] != "yes" {
			missing = append(missing, f[0])
		}
	}
	return missing
}

func sameSize(got [2]float64, w, h float64) bool {
	return math.Abs(got[0]-w) <= sizeToleranceMM && math.Abs(got[1]-h) <= sizeToleranceMM
}

func describeAssertion(a assertion) string {
	if a.Feature != "" {
		return a.Feature
	}
	switch a.Type {
	case "page_count_between":
		return fmt.Sprintf("%d to %d pages", a.Min, a.Max)
	case "text_on_page":
		return fmt.Sprintf("page %d matches %s", a.Page, a.Regex)
	case "header_on_every_page":
		return fmt.Sprintf("header %s on every page from %d", a.Regex, max(a.From, 1))
	case "page_size":
		return fmt.Sprintf("page %d is %v mm", a.Page, a.MM)
	case "toc_numbers_match":
		return fmt.Sprintf("contents on page %d give the pages of %s", a.TocPage, strings.Join(a.Entries, ", "))
	}
	return a.Type
}

// check evaluates one assertion; detail says why it failed.
func check(a assertion, d document) (ok bool, detail string) {
	page := func(n int) (string, bool) {
		if n < 1 || n > len(d.pages) {
			return "", false
		}
		return d.pages[n-1], true
	}
	switch a.Type {
	case "page_count_between":
		n := len(d.pages)
		return n >= a.Min && n <= a.Max, fmt.Sprintf("%d pages", n)
	case "text_on_page":
		re, err := regexp.Compile(a.Regex)
		if err != nil {
			return false, err.Error()
		}
		text, found := page(a.Page)
		if !found {
			return false, fmt.Sprintf("no page %d", a.Page)
		}
		if !re.MatchString(text) {
			return false, fmt.Sprintf("not on page %d", a.Page)
		}
		return true, ""
	case "header_on_every_page":
		re, err := regexp.Compile(a.Regex)
		if err != nil {
			return false, err.Error()
		}
		from := max(a.From, 1)
		if len(d.pages) < from {
			return false, fmt.Sprintf("only %d pages", len(d.pages))
		}
		var missing []string
		for i := from - 1; i < len(d.pages); i++ {
			if !re.MatchString(strings.Join(firstLines(d.pages[i], headerLines), "\n")) {
				missing = append(missing, strconv.Itoa(i+1))
			}
		}
		if len(missing) > 0 {
			return false, fmt.Sprintf("missing on %d pages, first %s", len(missing), missing[0])
		}
		return true, ""
	case "page_size":
		if a.Page < 1 || a.Page > len(d.sizes) || len(a.MM) != 2 {
			return false, fmt.Sprintf("no page %d", a.Page)
		}
		got := d.sizes[a.Page-1]
		return sameSize(got, a.MM[0], a.MM[1]), fmt.Sprintf("%.1f x %.1f mm", got[0], got[1])
	case "toc_numbers_match":
		return tocNumbersMatch(a, d)
	case "found_text", "found_size", "found_odd", "found_boxes", "found_top", "found_word", "found_color", "found_height":
		return checkFound(a, d)
	case "all":
		for _, part := range a.All {
			if ok, detail := check(part, d); !ok {
				return false, strings.TrimSpace(part.Regex + " " + detail)
			}
		}
		return len(a.All) > 0, ""
	case "reference":
		return reference(a, d)
	case "pairs_on_same_page":
		return pairsOnSamePage(a, d)
	case "header_follows":
		return headerFollows(a, d)
	case "page_numbers":
		return pageNumbers(a, d)
	}
	return false, "unknown assertion " + a.Type
}

func firstLines(text string, n int) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			out = append(out, s)
			if len(out) == n {
				break
			}
		}
	}
	return out
}

var trailingNumber = regexp.MustCompile(`(\d+)\s*$`)

// tocNumbersMatch checks that each printed page number is the page where that heading really is: the first page,
// other than the contents, with a line that is the heading.
func tocNumbersMatch(a assertion, d document) (bool, string) {
	if a.TocPage < 1 || a.TocPage > len(d.pages) || len(a.Entries) == 0 {
		return false, fmt.Sprintf("no page %d", a.TocPage)
	}
	var wrong []string
	for _, entry := range a.Entries {
		printed := 0
		for _, line := range strings.Split(d.pages[a.TocPage-1], "\n") {
			if strings.Contains(line, entry) {
				if m := trailingNumber.FindStringSubmatch(line); m != nil {
					printed, _ = strconv.Atoi(m[1])
				}
				break
			}
		}
		real := 0
		for i, text := range d.pages {
			if i == a.TocPage-1 {
				continue
			}
			if slices.ContainsFunc(strings.Split(text, "\n"), func(l string) bool { return strings.TrimSpace(l) == entry }) {
				real = i + 1
				break
			}
		}
		switch {
		case real == 0:
			wrong = append(wrong, entry+": heading not found")
		case printed == 0:
			wrong = append(wrong, entry+": no number in the contents")
		case printed != real:
			wrong = append(wrong, fmt.Sprintf("%s: says %d, is on %d", entry, printed, real))
		}
	}
	return len(wrong) == 0, strings.Join(wrong, "; ")
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

// content compares a PDF's text with the expected lines: recall is the share found, order the share of those found
// that come in the expected order (the longest non-decreasing run of their positions).
func content(expected []string, pages []string) (recall, order float64) {
	text := collapse(strings.Join(pages, "\n"))
	var positions []int
	total := 0
	for _, line := range expected {
		if line = collapse(line); line == "" {
			continue
		}
		total++
		if i := strings.Index(text, line); i >= 0 {
			positions = append(positions, i)
		}
	}
	if total == 0 || len(positions) == 0 {
		return 0, 0
	}
	var tails []int
	for _, p := range positions {
		i, _ := slices.BinarySearch(tails, p+1)
		if i == len(tails) {
			tails = append(tails, p)
		} else {
			tails[i] = p
		}
	}
	return float64(len(positions)) / float64(total), float64(len(tails)) / float64(len(positions))
}

// paperMM is the size a request asks for: the server's inch sizes.
func paperMM(fields map[string]string) (w, h float64) {
	sizes := map[string][2]float64{"A3": {11.7, 16.5}, "A5": {5.8, 8.3}, "Letter": {8.5, 11}, "Legal": {8.5, 14},
		"Tabloid": {11, 17}}
	s, ok := sizes[fields["page_size"]]
	if !ok {
		s = [2]float64{8.3, 11.7}
	}
	if fields["landscape"] == "true" {
		s[0], s[1] = s[1], s[0]
	}
	return s[0] * 25.4, s[1] * 25.4
}

func lastLines(text string, n int) []string {
	lines := firstLines(text, strings.Count(text, "\n")+1)
	return lines[max(0, len(lines)-n):]
}

// checkFound checks the page that a.Find is on (or a page after it), wherever the engine put it.
func checkFound(a assertion, d document) (bool, string) {
	find, err := regexp.Compile(a.Find)
	if err != nil {
		return false, err.Error()
	}
	n := slices.IndexFunc(d.pages, find.MatchString)
	if n < 0 {
		return false, "section not found"
	}
	n += a.Offset
	if n < 0 || n >= len(d.pages) || n >= len(d.sizes) {
		return false, fmt.Sprintf("no page %d", n+1)
	}
	switch a.Type {
	case "found_size":
		if len(a.MM) != 2 {
			return false, "no size given"
		}
		got := d.sizes[n]
		return sameSize(got, a.MM[0], a.MM[1]), fmt.Sprintf("page %d is %.1f x %.1f mm", n+1, got[0], got[1])
	case "found_top":
		// the first word below a.MM[0], where the header ends, must start above a.MM[1]
		if len(a.MM) != 2 || n >= len(d.words) {
			return false, "no positions"
		}
		top := math.Inf(1)
		for _, w := range d.words[n] {
			if w.box[1] > a.MM[0] {
				top = min(top, w.box[1])
			}
		}
		return top <= a.MM[1], fmt.Sprintf("page %d starts at %.1f mm", n+1, top)
	case "found_height":
		re, err := regexp.Compile(a.Regex)
		if err != nil || n >= len(d.words) {
			return false, "no positions"
		}
		for _, w := range d.words[n] {
			if re.MatchString(w.text) {
				h := w.box[3] - w.box[1]
				return h >= float64(a.Min), fmt.Sprintf("%.1f mm high", h)
			}
		}
		return false, "word not found"
	case "found_word":
		return wordInArea(a, d, n)
	case "found_color":
		return colorInArea(a, d, n)
	case "found_boxes":
		// the side boxes may be printed sideways, which pdftotext can split
		text := strings.Join(strings.Fields(d.pages[n]), "")
		missing := slices.DeleteFunc(slices.Clone(a.Entries), func(e string) bool { return strings.Contains(text, e) })
		return len(missing) == 0, fmt.Sprintf("%d missing: %s", len(missing), strings.Join(missing, ", "))
	case "found_odd":
		return n%2 == 0, fmt.Sprintf("starts on page %d", n+1)
	}
	re, err := regexp.Compile(a.Regex)
	if err != nil {
		return false, err.Error()
	}
	text := d.pages[n]
	switch a.Area {
	case "top":
		text = strings.Join(firstLines(text, headerLines), "\n")
	case "bottom":
		text = strings.Join(lastLines(text, headerLines), "\n")
	}
	if re.MatchString(text) == a.Not {
		return false, fmt.Sprintf("wrong on page %d", n+1)
	}
	return true, ""
}

// pairsOnSamePage checks that each number that a.Regex finds is on a page where a.Second finds it too, but not
// directly after it: then the note was printed in the text.
func pairsOnSamePage(a assertion, d document) (bool, string) {
	first, err := regexp.Compile(a.Regex)
	if err != nil {
		return false, err.Error()
	}
	second, err := regexp.Compile(a.Second)
	if err != nil {
		return false, err.Error()
	}
	total, apart := 0, []string{}
	for _, text := range d.pages {
		here := map[string]bool{}
		for _, m := range second.FindAllStringSubmatch(text, -1) {
			here[m[1]] = true
		}
		for _, m := range first.FindAllStringSubmatchIndex(text, -1) {
			total++
			number, rest := text[m[2]:m[3]], strings.TrimSpace(text[m[1]:])
			next := second.FindStringSubmatchIndex(rest)
			if !here[number] || (next != nil && next[0] == 0) {
				apart = append(apart, number)
			}
		}
	}
	if total < a.Min {
		return false, fmt.Sprintf("%d found, want %d", total, a.Min)
	}
	if len(apart) > 0 {
		return false, fmt.Sprintf("%d of %d in the text, on another page or missing, first %s", len(apart), total, apart[0])
	}
	return true, fmt.Sprintf("%d pairs", total)
}

// headerFollows checks string-set: the top lines name (a.Second) the first heading (a.Regex) of the page, else the
// last one before it. A heading is a line of its own below the top line.
func headerFollows(a assertion, d document) (bool, string) {
	heading, err := regexp.Compile(a.Regex)
	if err != nil {
		return false, err.Error()
	}
	header, err := regexp.Compile(a.Second)
	if err != nil {
		return false, err.Error()
	}
	current, checked, wrong := "", 0, []string{}
	for i := max(a.From, 1) - 1; i < len(d.pages); i++ {
		lines := firstLines(d.pages[i], strings.Count(d.pages[i], "\n")+1)
		top := ""
		if len(lines) > 0 {
			if m := header.FindStringSubmatch(lines[0]); m != nil {
				top = m[1]
			}
		}
		want, last := current, current
		for _, line := range lines[min(1, len(lines)):] {
			if m := heading.FindStringSubmatch(line); m != nil {
				if last == current {
					want = m[1]
				}
				last = m[1]
			}
		}
		current = last
		if want == "" {
			continue
		}
		checked++
		if top != want {
			wrong = append(wrong, strconv.Itoa(i+1))
		}
	}
	if checked < a.Min {
		return false, fmt.Sprintf("%d pages checked, want %d", checked, a.Min)
	}
	if len(wrong) > 0 {
		return false, fmt.Sprintf("wrong or missing on %d of %d pages, first %s", len(wrong), checked, wrong[0])
	}
	return true, fmt.Sprintf("%d pages", checked)
}

// pageNumbers checks counter(page) and counter(pages): a.Regex finds both in the last lines of each page.
func pageNumbers(a assertion, d document) (bool, string) {
	re, err := regexp.Compile(a.Regex)
	if err != nil {
		return false, err.Error()
	}
	from := max(a.From, 1)
	if len(d.pages) < from {
		return false, fmt.Sprintf("only %d pages", len(d.pages))
	}
	var wrong []string
	for i := from - 1; i < len(d.pages); i++ {
		text := d.pages[i]
		if a.Area != "page" { // vertical pages have no last line
			text = strings.Join(lastLines(text, headerLines), "\n")
		}
		m := re.FindStringSubmatch(text)
		if m == nil || m[1] != strconv.Itoa(i+1) || m[2] != strconv.Itoa(len(d.pages)) {
			wrong = append(wrong, strconv.Itoa(i+1))
		}
	}
	if len(wrong) > 0 {
		return false, fmt.Sprintf("wrong or missing on %d pages, first %s", len(wrong), wrong[0])
	}
	return true, ""
}

// wordInArea checks that a word that a.Regex matches has its centre in the area a.MM (left, top, right, bottom).
func wordInArea(a assertion, d document, n int) (bool, string) {
	re, err := regexp.Compile(a.Regex)
	if err != nil {
		return false, err.Error()
	}
	if len(a.MM) != 4 || n >= len(d.words) {
		return false, "no positions"
	}
	detail := fmt.Sprintf("not on page %d", n+1)
	for _, w := range d.words[n] {
		if !re.MatchString(w.text) {
			continue
		}
		x, y := (w.box[0]+w.box[2])/2, (w.box[1]+w.box[3])/2
		if x >= a.MM[0] && x <= a.MM[2] && y >= a.MM[1] && y <= a.MM[3] {
			return !a.Not, ""
		}
		detail = fmt.Sprintf("at %.0f, %.0f mm on page %d", x, y, n+1)
	}
	return a.Not, detail
}

// colorInArea checks how much of the area a.MM has the colour a.Color.
func colorInArea(a assertion, d document, n int) (bool, string) {
	want, err := strconv.ParseUint(a.Color, 16, 32)
	if err != nil || len(a.MM) != 4 || a.Share <= 0 || d.image == nil {
		return false, "no colour, area or image"
	}
	img, err := d.image(n)
	if err != nil {
		return false, err.Error()
	}
	bounds := img.Bounds()
	px := func(mm float64) int { return int(math.Round(mm / 25.4 * 96)) }
	area := image.Rect(px(a.MM[0]), px(a.MM[1]), px(a.MM[2]), px(a.MM[3])).Intersect(bounds)
	if area.Empty() {
		return false, "the area is not on the page"
	}
	near := func(v uint32, shift int) bool {
		return math.Abs(float64(v>>8)-float64(want>>shift&255)) < 48
	}
	hits := 0
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if near(r, 16) && near(g, 8) && near(b, 0) {
				hits++
			}
		}
	}
	share := float64(hits) / float64(area.Dx()*area.Dy())
	return (share >= a.Share) != a.Not, fmt.Sprintf("%.2f%% of the area on page %d", share*100, n+1)
}

func number(s string) int {
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	values := map[rune]int{'i': 1, 'v': 5, 'x': 10, 'l': 50, 'c': 100}
	total, last := 0, 0
	for _, r := range slices.Backward([]rune(strings.ToLower(s))) {
		v := values[r]
		if v == 0 {
			return -1
		}
		if v < last {
			v = -v
		} else {
			last = v
		}
		total += v
	}
	return total
}

// reference checks that the number that a.Regex finds is the page that has a.Second.
func reference(a assertion, d document) (bool, string) {
	re, err := regexp.Compile(a.Regex)
	if err != nil {
		return false, err.Error()
	}
	target, err := regexp.Compile(a.Second)
	if err != nil {
		return false, err.Error()
	}
	page := slices.IndexFunc(d.pages, target.MatchString) + 1
	for _, text := range d.pages {
		if m := re.FindStringSubmatch(text); m != nil {
			return page > 0 && number(m[1]) == page, fmt.Sprintf("says %s, is on %d", m[1], page)
		}
	}
	return false, "no number"
}
