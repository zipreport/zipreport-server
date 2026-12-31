// SPDX-License-Identifier: MIT

package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// report is one document written as Markdown and as self-contained HTML.
type report struct {
	md, html strings.Builder
}

func (r *report) heading(level int, text string) {
	fmt.Fprintf(&r.md, "%s %s\n\n", strings.Repeat("#", level), text)
	fmt.Fprintf(&r.html, "<h%d>%s</h%d>\n", level, html.EscapeString(text), level)
}

func (r *report) text(format string, args ...any) {
	s := fmt.Sprintf(format, args...)
	fmt.Fprintf(&r.md, "%s\n\n", s)
	fmt.Fprintf(&r.html, "<p>%s</p>\n", html.EscapeString(s))
}

func (r *report) table(header []string, rows [][]string) {
	escape := strings.NewReplacer("|", `\|`, "\n", " ")
	line := func(cells []string) {
		r.md.WriteString("|")
		for _, c := range cells {
			r.md.WriteString(" " + escape.Replace(c) + " |")
		}
		r.md.WriteString("\n")
	}
	line(header)
	line(slices.Repeat([]string{"---"}, len(header)))
	r.html.WriteString("<table><tr>")
	for _, h := range header {
		fmt.Fprintf(&r.html, "<th>%s</th>", html.EscapeString(h))
	}
	r.html.WriteString("</tr>\n")
	for _, row := range rows {
		line(row)
		r.html.WriteString("<tr>")
		for _, c := range row {
			fmt.Fprintf(&r.html, "<td>%s</td>", html.EscapeString(c))
		}
		r.html.WriteString("</tr>\n")
	}
	r.md.WriteString("\n")
	r.html.WriteString("</table>\n")
}

func (r *report) image(dir, path, label string) {
	data, err := os.ReadFile(filepath.Join(dir, path))
	if err != nil {
		fmt.Fprintf(&r.html, "<figure><figcaption>%s: no such page</figcaption></figure>\n", html.EscapeString(label))
		return
	}
	fmt.Fprintf(&r.md, "![%s](%s)\n", label, filepath.ToSlash(path))
	fmt.Fprintf(&r.html, "<figure><img alt=%q src=\"data:image/png;base64,%s\"><figcaption>%s</figcaption></figure>\n",
		html.EscapeString(label), base64.StdEncoding.EncodeToString(data), html.EscapeString(label))
}

func readLines[T any](path string) ([]T, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []T
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		var v T
		if err := json.Unmarshal(sc.Bytes(), &v); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		out = append(out, v)
	}
	return out, sc.Err()
}

// cellStats is one case x clients x lane over all blocks.
type cellStats struct {
	latencies  []float64
	p50        []float64 // per block
	throughput []float64 // per block
	cpuUsec    int64
	requests   int
	errors     int
	bytes      []float64
}

type cellKey struct {
	c       string
	clients int
	lane    string
}

func aggregate(requests []requestRecord, cells []cellRecord) map[cellKey]*cellStats {
	out := map[cellKey]*cellStats{}
	get := func(k cellKey) *cellStats {
		if out[k] == nil {
			out[k] = &cellStats{}
		}
		return out[k]
	}
	perBlock := map[cellKey]map[int][]float64{}
	for _, r := range requests {
		k := cellKey{r.Case, r.Clients, r.Lane}
		s := get(k)
		if r.Error != "" {
			continue
		}
		s.latencies = append(s.latencies, r.LatencyMs)
		s.bytes = append(s.bytes, float64(r.Bytes))
		if perBlock[k] == nil {
			perBlock[k] = map[int][]float64{}
		}
		perBlock[k][r.Block] = append(perBlock[k][r.Block], r.LatencyMs)
	}
	for _, c := range cells {
		k := cellKey{c.Case, c.Clients, c.Lane}
		s := get(k)
		s.requests += c.Requests
		s.errors += c.Errors
		s.cpuUsec += c.CPUUsec
		if values := perBlock[k][c.Block]; len(values) > 0 && c.Seconds > 0 {
			s.p50 = append(s.p50, median(values))
			s.throughput = append(s.throughput, float64(c.Requests-c.Errors)/c.Seconds)
		}
	}
	return out
}

func valueRange(values []float64, format string) string {
	if len(values) == 0 {
		return "-"
	}
	return fmt.Sprintf(format+" ("+format+" to "+format+")", median(values), slices.Min(values), slices.Max(values))
}

// hostLoad is where the run was disturbed: the lanes with a block that started above the load limit, and the cells
// during which other processes kept more CPUs than that busy. The limit is the one the run was started with, or
// -max-load's default for a run that did not record it.
func hostLoad(meta *runMeta, cells []cellRecord, blocks []blockRecord) (limit float64, lanes map[string]bool,
	loadedCells map[cellKey]bool) {
	limit, err := strconv.ParseFloat(meta.Params["max_load"], 64)
	if err != nil {
		limit = defaultMaxLoad
	}
	lanes, loadedCells = map[string]bool{}, map[cellKey]bool{}
	for _, b := range blocks {
		if b.LoadAverage > limit {
			lanes[b.Lane] = true
		}
	}
	for _, c := range cells {
		if c.OtherCPUs > limit {
			loadedCells[cellKey{c.Case, c.Clients, c.Lane}] = true
		}
	}
	return limit, lanes, loadedCells
}

// unjudged counts the comparisons with the baseline that could not have got a verdict, whatever their numbers.
func unjudged(meta *runMeta, requests []requestRecord, cells []cellRecord, blocks []blockRecord) (n int) {
	stats := aggregate(requests, cells)
	_, loaded, loadedCells := hostLoad(meta, cells, blocks)
	for _, name := range meta.Cases {
		for _, clients := range meta.Clients {
			judged := func(lane string) bool {
				key := cellKey{name, clients, lane}
				s := stats[key]
				return s != nil && s.errors == 0 && len(s.p50) >= verdictBlocks && len(s.throughput) >= verdictBlocks &&
					!loaded[lane] && !loadedCells[key]
			}
			for _, l := range meta.Lanes[1:] {
				if !judged(l.Name) || !judged(meta.Lanes[0].Name) {
					n++
				}
			}
		}
	}
	return n
}

// performance writes the timing tables and returns how many cells have a verdict.
func performance(r *report, meta *runMeta, requests []requestRecord, cells []cellRecord, blocks []blockRecord) (decided int) {
	stats := aggregate(requests, cells)
	baseline := meta.Lanes[0].Name
	r.heading(2, "Performance")
	limit, loaded, loadedCells := hostLoad(meta, cells, blocks)
	otherMax := map[cellKey]float64{}
	for _, c := range cells {
		key := cellKey{c.Case, c.Clients, c.Lane}
		otherMax[key] = max(otherMax[key], c.OtherCPUs)
	}
	if meta.Quick || meta.Params["blocks"] == "1" {
		r.text("Fewer than %d blocks per lane: numbers only, no verdicts.", verdictBlocks)
	}
	r.text("p50 and throughput are the median over the blocks, with the range of the blocks. Only they get a verdict, "+
		"against %s: \"faster\" or \"slower\" needs block ranges that do not overlap and medians at least %.0f %% apart. "+
		"p95, p99, CPU time and PDF size are printed without one. A failed request makes a cell invalid.",
		baseline, verdictDifference*100)
	for _, name := range meta.Cases {
		r.heading(3, name)
		var rows [][]string
		for _, clients := range meta.Clients {
			base := stats[cellKey{name, clients, baseline}]
			cellDecided := false
			for _, l := range meta.Lanes {
				s := stats[cellKey{name, clients, l.Name}]
				if s == nil {
					continue
				}
				v50, vt := "", ""
				switch {
				case s.errors > 0 || (base != nil && base.errors > 0):
					v50, vt = "invalid cell", "invalid cell"
				case l.Name != baseline && (loaded[l.Name] || loaded[baseline] ||
					loadedCells[cellKey{name, clients, l.Name}] || loadedCells[cellKey{name, clients, baseline}]):
					v50, vt = "no verdict: load", "no verdict: load"
				case l.Name != baseline && base != nil:
					v50 = verdict(s.p50, base.p50, true)
					vt = verdict(s.throughput, base.throughput, false)
					for _, v := range []string{v50, vt} {
						cellDecided = cellDecided || v == verdictFaster || v == verdictSlower
					}
				}
				cpu := "-"
				if ok := s.requests - s.errors; ok > 0 {
					cpu = fmt.Sprintf("%.3f", float64(s.cpuUsec)/1e6/float64(s.requests))
				}
				rows = append(rows, []string{strconv.Itoa(clients), l.Name,
					valueRange(s.p50, "%.0f"), v50,
					fmt.Sprintf("%.0f", percentile(s.latencies, 95)), fmt.Sprintf("%.0f", percentile(s.latencies, 99)),
					valueRange(s.throughput, "%.2f"), vt, strconv.Itoa(s.requests), strconv.Itoa(s.errors), cpu,
					fmt.Sprintf("%.0f", median(s.bytes)/1024),
					fmt.Sprintf("%.2f", otherMax[cellKey{name, clients, l.Name}])})
			}
			if cellDecided {
				decided++
			}
		}
		r.table([]string{"clients", "lane", "p50 ms", "p50 verdict", "p95 ms", "p99 ms", "PDF/s", "PDF/s verdict",
			"requests", "errors", "CPU s/job", "PDF KiB", "other CPUs, max"}, rows)
	}
	r.heading(3, "Per block")
	var rows [][]string
	for _, l := range meta.Lanes {
		var startup, peak []float64
		for _, b := range blocks {
			if b.Lane == l.Name {
				startup = append(startup, b.StartupMs)
				peak = append(peak, float64(b.PeakMemory)/(1<<20))
			}
		}
		rows = append(rows, []string{l.Name, valueRange(startup, "%.0f"), valueRange(peak, "%.0f")})
	}
	r.table([]string{"lane", "container start to first PDF, ms", "peak memory, MiB"}, rows)
	r.text("Load average before each block. A comparison with a lane that had a block above %g gets no verdict, and "+
		"neither does a cell during which processes other than the measured server and the load generator kept more "+
		"than that many CPUs busy.", limit)
	rows = nil
	for _, b := range blocks {
		rows = append(rows, []string{strconv.Itoa(b.Block), b.Lane, fmt.Sprintf("%.2f", b.LoadAverage)})
	}
	r.table([]string{"block", "lane", "load before"}, rows)
	return decided
}

func quality(r *report, dir string, results []*qualityResult) {
	r.heading(2, "Print quality")
	r.text("Ordinary reports and paged media are two tables and are never added up: the paged-media cases test what " +
		"zchromium was built for, so choosing them favours it, and a combined score would hide that.")
	r.text("\"How different\" is the structural similarity (SSIM) of pages rasterised at 96 dpi against the baseline: " +
		"1 is identical. It is not a score, as no engine is the reference.")
	for _, group := range []struct{ id, title string }{{"ordinary", "Ordinary reports"}, {"paged", "Paged media"}} {
		var in []*qualityResult
		for _, q := range results {
			if q.Group == group.id {
				in = append(in, q)
			}
		}
		if len(in) == 0 {
			continue
		}
		r.heading(3, group.title)
		var rows, assertions [][]string
		for _, q := range in {
			if q.Error != "" {
				rows = append(rows, []string{q.Case, q.Lane, "no PDF: " + q.Error, "", "", "", "", "", ""})
				assertions = append(assertions, []string{q.Case, q.Lane, "rendered", "FAIL", q.Error})
				continue
			}
			qpdf := map[int]string{0: "clean", 3: "warnings", 2: "errors"}[q.QpdfStatus]
			boxes := strconv.Itoa(q.WrongBoxes)
			if q.WrongBoxes < 0 {
				boxes = "from @page"
			}
			different, extra := "-", "-"
			if len(q.SSIM) > 0 {
				different = fmt.Sprintf("mean %.3f, lowest %.3f", mean(q.SSIM), slices.Min(q.SSIM))
				extra = strconv.Itoa(len(q.ExtraPages))
			}
			fonts := "all"
			if len(q.Unembedded) > 0 {
				fonts = "missing " + strings.Join(q.Unembedded, ", ")
			}
			rows = append(rows, []string{q.Case, q.Lane, strconv.Itoa(q.Pages), qpdf, fonts, boxes,
				fmt.Sprintf("%.3f / %.3f", q.Recall, q.Order), different, extra})
			for _, a := range q.Assertions {
				result := "pass"
				if !a.Pass {
					result = "FAIL"
				}
				assertions = append(assertions, []string{q.Case, q.Lane, a.Assertion, result, a.Detail})
			}
		}
		r.table([]string{"case", "lane", "pages", "qpdf", "fonts embedded", "wrong page boxes", "text recall / order",
			"how different", "extra pages"}, rows)
		r.table([]string{"case", "lane", "assertion", "result", "detail"}, assertions)
		var notes []string
		for _, q := range in {
			if q.Note != "" && !slices.Contains(notes, q.Case+": "+q.Note) {
				notes = append(notes, q.Case+": "+q.Note)
			}
		}
		for _, n := range notes {
			r.text("%s", n)
		}
	}
	r.heading(2, "Pages side by side")
	r.text("The first %d pages of each case and the %d most different ones.", shownFirst, shownDifferent)
	for i, q := range results {
		if i > 0 && results[i-1].Case == q.Case || len(q.ShownPages) == 0 {
			continue
		}
		r.heading(3, q.Case)
		images, _ := filepath.Glob(filepath.Join(dir, q.ImagePrefix, "page-*.png"))
		width := 0
		if len(images) > 0 {
			width = len(strings.TrimSuffix(strings.TrimPrefix(filepath.Base(images[0]), "page-"), ".png"))
		}
		for _, page := range q.ShownPages {
			r.html.WriteString("<div class=\"pair\">")
			for _, other := range results {
				if other.Case == q.Case {
					r.image(dir, filepath.Join(other.ImagePrefix, fmt.Sprintf("page-%0*d.png", width, page)),
						fmt.Sprintf("%s, page %d", other.Lane, page))
				}
			}
			r.html.WriteString("</div>\n")
			r.md.WriteString("\n")
		}
	}
}

func mean(values []float64) float64 {
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	return sum / float64(len(values))
}

const htmlHead = `<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><title>Render server benchmark</title><style>
body { font: 14px/1.45 sans-serif; margin: 2em; color: #111; background: #fff; }
table { border-collapse: collapse; margin: 1em 0; } th, td { border: 1px solid #bbb; padding: 3px 8px; text-align: left; }
.pair { display: flex; gap: 1em; align-items: flex-start; } figure { margin: 0 0 1em; }
.pair img { width: 390px; border: 1px solid #999; }
</style></head><body>
`

func writeReport(o *options) error {
	dir, err := o.resultsDir()
	if err != nil {
		return err
	}
	// a directory with quality results only has no meta.json
	var meta runMeta
	var requests []requestRecord
	var cells []cellRecord
	var blocks []blockRecord
	switch err := readJSON(filepath.Join(dir, "meta.json"), &meta); {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return err
	default:
		if requests, err = readLines[requestRecord](filepath.Join(dir, "requests.jsonl")); err != nil {
			return err
		}
		if cells, err = readLines[cellRecord](filepath.Join(dir, "cells.jsonl")); err != nil {
			return err
		}
		if blocks, err = readLines[blockRecord](filepath.Join(dir, "blocks.jsonl")); err != nil {
			return err
		}
	}
	var results []*qualityResult
	if err := readJSON(filepath.Join(dir, "quality.json"), &results); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	r := &report{}
	title := "Benchmark: render servers"
	switch {
	case meta.Quick:
		title += " (smoke run, not a measurement)"
	case meta.AA:
		title += " (A/A control run)"
	}
	r.heading(1, title)
	var aaErr error
	if len(meta.Lanes) > 0 {
		r.text("Started %s. CPU: %s, %s CPUs. Kernel %s, Docker %s.", meta.Started, meta.Host["cpu"], meta.Host["cpus"],
			meta.Host["kernel"], meta.Host["docker"])
		p := meta.Params
		r.text("Server limits: %s CPUs (set %s), %s memory, %s shm, concurrency %s; load generator on CPUs %q. "+
			"%s blocks per lane, cells of at least %s requests and %s, at most %s, %s warm-up requests; seed %d.",
			p["cpus"], p["cpuset"], p["memory"], p["shm_size"], p["concurrency"], p["load_cpus"], p["blocks"],
			p["min_requests"], p["min_time"], p["max_time"], p["warmup"], meta.Seed)
		var lanes [][]string
		for _, l := range meta.Lanes {
			lanes = append(lanes, []string{l.Name, l.Image, meta.Images[l.Name]})
		}
		r.table([]string{"lane", "image", "id and digests"}, lanes)
		r.text("Every lane is the same server and differs in the browser only. The browsers run without their sandbox, as " +
			"zipreport-server runs them in containers.")

		if meta.Unpinned {
			r.text("Docker dropped --cpuset-cpus on this host: the servers were limited to %s CPUs but not pinned.", p["cpus"])
		}
		decided := performance(r, &meta, requests, cells, blocks)
		if meta.AA {
			total := len(meta.Cases) * len(meta.Clients)
			r.text("A/A control: %d of %d cells have a verdict; more than one means the harness is biased.", decided, total)
			switch blind := unjudged(&meta, requests, cells, blocks); {
			case decided > 1:
				aaErr = fmt.Errorf("A/A control failed: %d cells have a verdict", decided)
			case blind > 0 || len(meta.Lanes) < 2:
				r.text("A/A control: inconclusive, %d comparisons could not get a verdict (a failed request, fewer than "+
					"%d blocks, or load on the host).", blind, verdictBlocks)
				aaErr = fmt.Errorf("A/A control inconclusive: %d comparisons could not get a verdict", blind)
			}
		}
	}
	if len(results) > 0 {
		quality(r, dir, results)
	}
	if err := os.WriteFile(filepath.Join(dir, "report.md"), []byte(r.md.String()), 0o644); err != nil {
		return err
	}
	page := htmlHead + r.html.String() + "</body></html>\n"
	if err := os.WriteFile(filepath.Join(dir, "report.html"), []byte(page), 0o644); err != nil {
		return err
	}
	fmt.Println("report:", filepath.Join(dir, "report.html"))
	return aaErr
}
