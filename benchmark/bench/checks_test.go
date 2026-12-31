// SPDX-License-Identifier: MIT

package main

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testdata holds what poppler printed for the toc-pagedjs and invoice cases rendered by the baseline.
func recorded(t *testing.T) document {
	t.Helper()
	text, err := os.ReadFile("testdata/toc.pdftotext.txt")
	require.NoError(t, err)
	info, err := os.ReadFile("testdata/toc.pdfinfo.txt")
	require.NoError(t, err)
	d := document{pages: parsePdftotext(string(text)), sizes: parsePdfinfo(string(info))}
	require.Len(t, d.pages, len(d.sizes))
	require.Greater(t, len(d.pages), 5)
	return d
}

var tocEntries = assertion{Type: "toc_numbers_match", TocPage: 1,
	Entries: []string{"Introduction", "Methods", "Results", "Discussion", "Appendix"}}

func TestTocNumbersMatch_RejectsWrongNumber(t *testing.T) {
	d := recorded(t)
	ok, detail := check(tocEntries, d)
	require.True(t, ok, detail)

	wrong := d
	wrong.pages = append([]string{strings.Replace(d.pages[0], "Methods ...... 3", "Methods ...... 4", 1)}, d.pages[1:]...)
	require.NotEqual(t, d.pages[0], wrong.pages[0])
	ok, detail = check(tocEntries, wrong)
	assert.False(t, ok)
	assert.Contains(t, detail, "Methods: says 4, is on 3")

	blank := d
	blank.pages = append([]string{strings.Replace(d.pages[0], "Methods ...... 3", "Methods", 1)}, d.pages[1:]...)
	ok, detail = check(tocEntries, blank)
	assert.False(t, ok)
	assert.Contains(t, detail, "Methods: no number")
}

func TestChecks_RejectMissingPage(t *testing.T) {
	d := recorded(t)
	count := assertion{Type: "page_count_between", Min: len(d.pages), Max: len(d.pages)}
	ok, detail := check(count, d)
	require.True(t, ok, detail)

	short := document{pages: d.pages[:len(d.pages)-1], sizes: d.sizes[:len(d.sizes)-1]}
	ok, _ = check(count, short)
	assert.False(t, ok)
	ok, _ = check(assertion{Type: "page_size", Page: len(d.pages), MM: []float64{210, 297}}, short)
	assert.False(t, ok, "size of a missing page")
	ok, _ = check(assertion{Type: "text_on_page", Page: len(d.pages), Regex: "."}, short)
	assert.False(t, ok, "text of a missing page")
}

func TestChecks_PageSizeAndHeader(t *testing.T) {
	d := recorded(t)
	ok, detail := check(assertion{Type: "page_size", Page: 1, MM: []float64{210, 297}}, d)
	assert.True(t, ok, detail)
	ok, _ = check(assertion{Type: "page_size", Page: 1, MM: []float64{297, 210}}, d)
	assert.False(t, ok, "landscape")

	header := assertion{Type: "header_on_every_page", From: 2, Regex: "Quarterly"}
	ok, _ = check(header, document{pages: []string{"cover", "Quarterly\nbody", "Quarterly\nbody"}})
	assert.True(t, ok)
	ok, detail = check(header, document{pages: []string{"cover", "Quarterly\nbody", "body"}})
	assert.False(t, ok)
	assert.Equal(t, "missing on 1 pages, first 3", detail)
	ok, _ = check(header, document{pages: []string{"cover", "a\nb\nc\nd\ne\nf\nQuarterly"}})
	assert.False(t, ok, "a match far down the page is not a header")
}

func TestContent_RejectsMissingAndReorderedText(t *testing.T) {
	d := recorded(t)
	expected := []string{"Contents", "Introduction paragraph 01.", "Methods paragraph 20.", "Appendix paragraph 18."}
	recall, order := content(expected, d.pages)
	require.Equal(t, 1.0, recall)
	require.Equal(t, 1.0, order)

	recall, _ = content(append(expected, "never printed"), d.pages)
	assert.Equal(t, 0.8, recall)
	_, order = content([]string{"Methods paragraph 20.", "Introduction paragraph 01."}, d.pages)
	assert.Equal(t, 0.5, order)
	recall, order = content(expected, []string{""})
	assert.Zero(t, recall)
	assert.Zero(t, order)
}

func TestUnembeddedFonts(t *testing.T) {
	out, err := os.ReadFile("testdata/invoice.pdffonts.txt")
	require.NoError(t, err)
	assert.Empty(t, unembeddedFonts(string(out)))
	missing := string(out) + "Helvetica                            Type 1            WinAnsi          no  no  no      12  0\n"
	assert.Equal(t, []string{"Helvetica"}, unembeddedFonts(missing))
}
