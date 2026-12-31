// SPDX-License-Identifier: MIT

package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// benchCase is corpus/<name>/case.json.
type benchCase struct {
	Name     string            `json:"-"`
	Group    string            `json:"group"` // "ordinary" or "paged"
	Timed    bool              `json:"timed,omitempty"`
	Quick    bool              `json:"quick,omitempty"` // part of bench-quick
	Generate string            `json:"generate,omitempty"`
	Source   string            `json:"source,omitempty"`  // print the document of this case
	PagedJS  bool              `json:"pagedjs,omitempty"` // add the paged.js polyfill to the document
	Lanes    []string          `json:"lanes,omitempty"`   // the only lanes that print it
	Fonts    []string          `json:"fonts"`
	Script   string            `json:"script"`
	Fields   map[string]string `json:"fields"`
	Text     string            `json:"text"`
	CSSSizes bool              `json:"css_sizes,omitempty"` // page boxes come from @page, not from the request
	Note     string            `json:"note,omitempty"`
	Assert   []assertion       `json:"assert"`
}

func (c benchCase) runsOn(l lane) bool { return len(c.Lanes) == 0 || slices.Contains(c.Lanes, l.Name) }

func loadCases(o *options) ([]benchCase, error) {
	paths, err := filepath.Glob(filepath.Join(o.dir, "corpus", "*", "case.json"))
	if err != nil {
		return nil, err
	}
	var cases []benchCase
	for _, path := range paths {
		var c benchCase
		if err := readJSON(path, &c); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		c.Name = filepath.Base(filepath.Dir(path))
		for i, a := range c.Assert {
			if len(a.Entries) == 1 && a.Entries[0] == "@chapters" {
				c.Assert[i].Entries = nil
				for n := 1; n <= bookChapters; n++ {
					c.Assert[i].Entries = append(c.Assert[i].Entries, bookChapter(n))
				}
			}
		}
		if len(o.cases) == 0 || slices.Contains(o.cases, c.Name) {
			cases = append(cases, c)
		}
	}
	if len(cases) == 0 || (len(o.cases) > 0 && len(cases) != len(o.cases)) {
		return nil, fmt.Errorf("cases not found under %s: %v", filepath.Join(o.dir, "corpus"), o.cases)
	}
	return cases, nil
}

// buildCorpus writes <out>/<case>.zpt and <out>/<case>.txt (the expected text). The same sources give the same bytes.
func buildCorpus(o *options, cases []benchCase, out string) error {
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	for _, c := range cases {
		files, expected, err := caseFiles(o, c)
		if err != nil {
			return fmt.Errorf("case %s: %w", c.Name, err)
		}
		data, err := zipFiles(files)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(out, c.Name+".zpt"), data, 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(out, c.Name+".txt"), expected, 0o644); err != nil {
			return err
		}
	}
	return nil
}

func caseFiles(o *options, c benchCase) (map[string][]byte, []byte, error) {
	files := map[string][]byte{}
	root := filepath.Join(o.dir, "corpus", c.Name)
	if c.Source != "" {
		root = filepath.Join(o.dir, "corpus", c.Source)
	}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		name, err := filepath.Rel(root, path)
		if err != nil || name == "case.json" || name == c.Text {
			return err
		}
		files[filepath.ToSlash(name)], err = os.ReadFile(path)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	for _, f := range c.Fonts {
		data, err := os.ReadFile(filepath.Join(o.dir, "corpus", "fonts", f))
		if err != nil {
			return nil, nil, err
		}
		files["fonts/"+f] = data
	}
	if c.PagedJS {
		polyfill, err := os.ReadFile(filepath.Join(o.dir, "corpus", "toc-pagedjs", "paged.polyfill.js"))
		if err != nil {
			return nil, nil, err
		}
		files["paged.polyfill.js"] = polyfill
		files["report.html"] = []byte(strings.Replace(string(files["report.html"]), "</head>", pagedJSHead, 1))
	}
	if c.Generate == "" {
		expected, err := os.ReadFile(filepath.Join(root, c.Text))
		return files, expected, err
	}
	generate, ok := generators[c.Generate]
	if !ok {
		return nil, nil, fmt.Errorf("unknown generator %q", c.Generate)
	}
	expected, err := generate(files)
	return files, []byte(strings.Join(expected, "\n") + "\n"), err
}

const pagedJSHead = `<script>window.PagedConfig = { after: function () { console.log("zpt-view-ready"); } };</script>
<script src="paged.polyfill.js"></script>
</head>`

func zipFiles(files map[string][]byte) ([]byte, error) {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	slices.Sort(names)
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range names {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: n, Method: zip.Deflate}) // no timestamps
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(files[n]); err != nil {
			return nil, err
		}
	}
	err := zw.Close()
	return buf.Bytes(), err
}

// generators add the large or binary content of a case to its files and return the expected text, one item per line.
// report.html is a template with the marker {{body}}.
var generators = map[string]func(files map[string][]byte) ([]string, error){
	"table-long": generateTable,
	"text-long":  generateText,
	"images":     generateImages,
	"book-long":  generateBook,
}

var words = strings.Fields("account amount annual audit balance branch budget capital central change client " +
	"contract control cost current data delivery demand department detail document domestic estimate " +
	"expense figure final finance forecast growth income increase industry interest internal inventory " +
	"invoice market material measure method monthly network office order output overall payment period " +
	"policy position price process product profit program project quarter rate record region report " +
	"result return revenue review sales schedule section service share standard statement stock supply " +
	"survey system target total trade transfer unit value volume")

func sentence(r *rand.Rand, n int) string {
	out := make([]string, n)
	for i := range out {
		out[i] = words[r.IntN(len(words))]
	}
	s := strings.Join(out, " ")
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

func fill(files map[string][]byte, body string) {
	files["report.html"] = []byte(strings.Replace(string(files["report.html"]), "{{body}}", body, 1))
}

func generateTable(files map[string][]byte) ([]string, error) {
	r := rand.New(rand.NewPCG(1, 2))
	var b strings.Builder
	var expected []string
	for i := 1; i <= 3300; i++ {
		id := fmt.Sprintf("R%05d", i)
		fmt.Fprintf(&b, "<tr><td>%s</td><td>%s %s</td><td>%d</td><td>%d.%02d</td></tr>\n",
			id, words[r.IntN(len(words))], words[r.IntN(len(words))], 1+r.IntN(90), r.IntN(5000), r.IntN(100))
		expected = append(expected, id)
	}
	fill(files, b.String())
	return expected, nil
}

func generateText(files map[string][]byte) ([]string, error) {
	r := rand.New(rand.NewPCG(3, 4))
	var b strings.Builder
	var expected []string
	for section := 1; section <= 300; section++ {
		heading := fmt.Sprintf("Section %03d", section)
		fmt.Fprintf(&b, "<h2>%s</h2>\n", heading)
		expected = append(expected, heading)
		for paragraph := 1; paragraph <= 8; paragraph++ {
			id := fmt.Sprintf("P%03d.%d", section, paragraph)
			fmt.Fprintf(&b, "<p>%s", id)
			for range 6 + r.IntN(4) {
				b.WriteString(" " + sentence(r, 8+r.IntN(10)))
			}
			b.WriteString("</p>\n")
			expected = append(expected, id)
		}
	}
	fill(files, b.String())
	return expected, nil
}

func generateImages(files map[string][]byte) ([]string, error) {
	r := rand.New(rand.NewPCG(5, 6))
	var b strings.Builder
	var expected []string
	for i := 1; i <= 24; i++ {
		img := image.NewRGBA(image.Rect(0, 0, 640, 400))
		cr, cg := uint8(r.IntN(256)), uint8(r.IntN(256))
		for y := range 400 {
			for x := range 640 {
				noise := uint8(r.IntN(24))
				img.Set(x, y, color.RGBA{cr/2 + uint8(x*127/640) + noise, cg/2 + uint8(y*127/400) + noise, uint8((x / 40 * y / 40) % 2 * 200), 255})
			}
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return nil, err
		}
		name := fmt.Sprintf("img%02d.png", i)
		files[name] = buf.Bytes()
		caption := fmt.Sprintf("Figure %02d", i)
		fmt.Fprintf(&b, "<figure><img src=%q width=\"640\" height=\"400\"><figcaption>%s</figcaption></figure>\n", name, caption)
		expected = append(expected, caption)
	}
	fill(files, b.String())
	return expected, nil
}

const bookChapters = 26

// generateBook writes a book: a cover, contents with page numbers, and chapters with footnotes, tables and figures.
func generateBook(files map[string][]byte) ([]string, error) {
	r := rand.New(rand.NewPCG(7, 8))
	var toc, b strings.Builder
	var expected []string
	note := 0
	for chapter := 1; chapter <= bookChapters; chapter++ {
		title := bookChapter(chapter)
		fmt.Fprintf(&toc, "<a href=\"#c%d\">%s</a>\n", chapter, title)
		fmt.Fprintf(&b, "<h1 id=\"c%d\">%s</h1>\n", chapter, title)
		expected = append(expected, title)
		for paragraph := 1; paragraph <= 14; paragraph++ {
			id := fmt.Sprintf("P%02d.%02d", chapter, paragraph)
			expected = append(expected, id)
			if paragraph == 5 || paragraph == 10 {
				fmt.Fprintf(&b, "<h2>Part %d.%d</h2>\n", chapter, paragraph/5)
			}
			fmt.Fprintf(&b, "<p>%s", id)
			for i := range 5 + r.IntN(4) {
				b.WriteString(" " + sentence(r, 8+r.IntN(10)))
				if i == 1 && paragraph%4 == 2 {
					note++
					fmt.Fprintf(&b, " Call%03d<span class=\"fn\">Note%03d %s</span>", note, note, sentence(r, 9+r.IntN(12)))
				}
			}
			b.WriteString("</p>\n")
			switch paragraph {
			case 4:
				b.WriteString("<table><thead><tr><th>Region</th><th>Item</th><th>Value</th></tr></thead><tbody>\n")
				for range 9 {
					fmt.Fprintf(&b, "<tr><td>%s</td><td>%s</td><td>%d.%02d</td></tr>\n",
						words[r.IntN(len(words))], words[r.IntN(len(words))], r.IntN(5000), r.IntN(100))
				}
				b.WriteString("</tbody></table>\n")
			case 9:
				b.WriteString("<figure><svg viewBox=\"0 0 400 140\" width=\"400\" height=\"140\">")
				for i := range 10 {
					h := 20 + r.IntN(110)
					fmt.Fprintf(&b, "<rect x=\"%d\" y=\"%d\" width=\"28\" height=\"%d\" fill=\"#47a\"/>", 10+i*39, 135-h, h)
				}
				fmt.Fprintf(&b, "</svg><figcaption>Figure %02d</figcaption></figure>\n", chapter)
				expected = append(expected, fmt.Sprintf("Figure %02d", chapter))
			}
		}
	}
	files["report.html"] = []byte(strings.Replace(string(files["report.html"]), "{{toc}}", toc.String(), 1))
	fill(files, b.String())
	return expected, nil
}

func bookChapter(n int) string {
	return fmt.Sprintf("Chapter %02d %s", n, sentence(rand.New(rand.NewPCG(9, uint64(n))), 2))
}
