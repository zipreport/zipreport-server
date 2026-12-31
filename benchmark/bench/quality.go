// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type assertionResult struct {
	Assertion string `json:"assertion"`
	Pass      bool   `json:"pass"`
	Detail    string `json:"detail,omitempty"`
}

type qualityResult struct {
	Case        string            `json:"case"`
	Group       string            `json:"group"`
	Note        string            `json:"note,omitempty"`
	Lane        string            `json:"lane"`
	Error       string            `json:"error,omitempty"` // no PDF
	Pages       int               `json:"pages"`
	QpdfStatus  int               `json:"qpdf_status"` // 0 clean, 3 warnings, 2 errors
	Unembedded  []string          `json:"unembedded_fonts,omitempty"`
	WrongBoxes  int               `json:"wrong_page_boxes"` // -1: sizes come from the document
	Recall      float64           `json:"text_recall"`
	Order       float64           `json:"text_order"`
	Assertions  []assertionResult `json:"assertions"`
	SSIM        []float64         `json:"ssim,omitempty"` // against the baseline, page by page
	ExtraPages  []int             `json:"extra_pages,omitempty"`
	ShownPages  []int             `json:"shown_pages,omitempty"`
	ImagePrefix string            `json:"image_prefix,omitempty"`
}

const (
	shownFirst     = 4 // pages shown side by side: the first ones and the most different ones
	shownDifferent = 2
)

// extract runs the tools image once over dir/doc.pdf.
func extract(o *options, dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	// qpdf reads a copy in /tmp: the AppArmor profile some hosts apply to /usr/bin/qpdf does not allow /work
	script := `cd /work && cp doc.pdf /tmp/doc.pdf && { qpdf --check /tmp/doc.pdf >qpdf.txt 2>&1; echo $? >qpdf.rc; } && ` +
		`pdfinfo -f 1 -l 100000 doc.pdf >info.txt && pdftotext -layout doc.pdf text.txt && ` +
		`pdftotext -bbox doc.pdf bbox.html && ` +
		`pdffonts doc.pdf >fonts.txt && pdftoppm -r 96 -png doc.pdf page`
	_, err = docker(context.Background(), "run", "--rm", "--network", "none",
		"-v", abs+":/work", o.toolsImage, "sh", "-c", script)
	return err
}

func pageImages(dir string) ([]string, error) {
	images, err := filepath.Glob(filepath.Join(dir, "page-*.png"))
	slices.Sort(images) // pdftoppm pads the numbers to one width
	return images, err
}

func pageImage(dir string, page int) (image.Image, error) {
	images, err := pageImages(dir)
	if err != nil {
		return nil, err
	}
	if page >= len(images) {
		return nil, fmt.Errorf("no image of page %d", page+1)
	}
	return readPNG(images[page])
}

func readPNG(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return png.Decode(f)
}

func greyImage(path string) (grey, error) {
	img, err := readPNG(path)
	if err != nil {
		return grey{}, err
	}
	return toGrey(img), nil
}

func analyse(o *options, c benchCase, l lane, corpus, dir string, r *qualityResult) error {
	if err := extract(o, dir); err != nil {
		return err
	}
	read := func(name string) (string, error) {
		data, err := os.ReadFile(filepath.Join(dir, name))
		return string(data), err
	}
	var files [5]string
	for i, name := range []string{"text.txt", "info.txt", "fonts.txt", "qpdf.rc", "bbox.html"} {
		s, err := read(name)
		if err != nil {
			return err
		}
		files[i] = s
	}
	d := document{pages: parsePdftotext(files[0]), sizes: parsePdfinfo(files[1]), words: parseBBox(files[4]),
		image: func(page int) (image.Image, error) { return pageImage(dir, page) }}
	r.Pages = len(d.sizes)
	r.Unembedded = unembeddedFonts(files[2])
	if _, err := fmt.Sscan(files[3], &r.QpdfStatus); err != nil {
		return err
	}
	if c.CSSSizes {
		r.WrongBoxes = -1
	} else {
		fields := c.Fields
		w, h := paperMM(fields)
		for _, size := range d.sizes {
			if !sameSize(size, w, h) {
				r.WrongBoxes++
			}
		}
	}
	expected, err := os.ReadFile(filepath.Join(corpus, c.Name+".txt"))
	if err != nil {
		return err
	}
	r.Recall, r.Order = content(strings.Split(string(expected), "\n"), d.pages)
	for _, a := range c.Assert {
		ok, detail := check(a, d)
		r.Assertions = append(r.Assertions, assertionResult{Assertion: describeAssertion(a), Pass: ok, Detail: detail})
	}
	return nil
}

// compare fills the visual differences of a lane against the baseline: how different, not how good.
func compare(base, other *qualityResult, baseDir, otherDir string) error {
	a, err := pageImages(baseDir)
	if err != nil {
		return err
	}
	b, err := pageImages(otherDir)
	if err != nil {
		return err
	}
	for i := range min(len(a), len(b)) {
		x, err := greyImage(a[i])
		if err != nil {
			return err
		}
		y, err := greyImage(b[i])
		if err != nil {
			return err
		}
		other.SSIM = append(other.SSIM, ssim(x, y))
	}
	for i := min(len(a), len(b)); i < max(len(a), len(b)); i++ {
		other.ExtraPages = append(other.ExtraPages, i+1)
	}
	shown := map[int]bool{}
	for i := range min(shownFirst, max(len(a), len(b))) {
		shown[i+1] = true
	}
	byDifference := make([]int, len(other.SSIM))
	for i := range byDifference {
		byDifference[i] = i
	}
	slices.SortStableFunc(byDifference, func(i, j int) int {
		switch {
		case other.SSIM[i] < other.SSIM[j]:
			return -1
		case other.SSIM[i] > other.SSIM[j]:
			return 1
		}
		return 0
	})
	for _, i := range byDifference[:min(shownDifferent, len(byDifference))] {
		shown[i+1] = true
	}
	for p := range shown {
		other.ShownPages = append(other.ShownPages, p)
	}
	slices.Sort(other.ShownPages)
	base.ShownPages = other.ShownPages
	return nil
}

func runQuality(o *options) error {
	out, err := o.resultsDir()
	if err != nil {
		return err
	}
	lanes, err := o.loadLanes()
	if err != nil {
		return err
	}
	// lanes of one image print the same
	var distinct []lane
	for _, l := range lanes {
		if !slices.ContainsFunc(distinct, func(d lane) bool { return d.Image == l.Image }) {
			distinct = append(distinct, l)
		}
	}
	cases, err := loadCases(o)
	if err != nil {
		return err
	}
	if o.quick && len(o.cases) == 0 {
		cases = slices.DeleteFunc(cases, func(c benchCase) bool { return !c.Quick })
	}
	corpus := filepath.Join(out, "corpus")
	if err := buildCorpus(o, cases, corpus); err != nil {
		return err
	}

	results := map[string]map[string]*qualityResult{}
	dirOf := func(c benchCase, l lane) string { return filepath.Join(out, "pages", c.Name, l.Name) }
	for _, l := range distinct {
		if _, err := imageID(l.Image); err != nil {
			return err
		}
		if err := func() error {
			s, err := startLane(o, l, out)
			if err != nil {
				return err
			}
			defer s.stop()
			for i, c := range slices.DeleteFunc(slices.Clone(cases), func(c benchCase) bool { return !c.runsOn(l) }) {
				r := &qualityResult{Case: c.Name, Group: c.Group, Note: c.Note, Lane: l.Name}
				if results[c.Name] == nil {
					results[c.Name] = map[string]*qualityResult{}
				}
				results[c.Name][l.Name] = r
				dir := dirOf(c, l)
				r.ImagePrefix = filepath.Join("pages", c.Name, l.Name)
				if err := os.RemoveAll(dir); err != nil {
					return err
				}
				if err := os.MkdirAll(dir, 0o755); err != nil {
					return err
				}
				req, err := caseRequest(c, corpus)
				if err != nil {
					return err
				}
				if i == 0 {
					if _, err := s.waitFirstPDF(req); err != nil {
						return err
					}
				}
				_, pdf, err := s.render(req)
				if err != nil {
					r.Error = err.Error()
					fmt.Printf("%-16s %-18s failed: %v\n", c.Name, l.Name, err)
					continue
				}
				if err := os.WriteFile(filepath.Join(dir, "doc.pdf"), pdf, 0o644); err != nil {
					return err
				}
				if err := analyse(o, c, l, corpus, dir, r); err != nil {
					return fmt.Errorf("case %s, lane %s: %w", c.Name, l.Name, err)
				}
				passed := 0
				for _, a := range r.Assertions {
					if a.Pass {
						passed++
					}
				}
				fmt.Printf("%-16s %-18s %4d pages, recall %.3f, %d/%d assertions\n", c.Name, l.Name, r.Pages,
					r.Recall, passed, len(r.Assertions))
			}
			return nil
		}(); err != nil {
			return err
		}
	}

	var all []*qualityResult
	for _, c := range cases {
		base := results[c.Name][distinct[0].Name]
		for _, l := range distinct {
			r := results[c.Name][l.Name]
			if r == nil { // the case is not for this lane
				continue
			}
			if l.Name != distinct[0].Name && base != nil && base.Error == "" && r.Error == "" {
				if err := compare(base, r, dirOf(c, distinct[0]), dirOf(c, l)); err != nil {
					return err
				}
			}
			all = append(all, r)
		}
	}
	if len(all) == 0 {
		return errors.New("nothing to check")
	}
	return writeJSON(filepath.Join(out, "quality.json"), all)
}
