// SPDX-License-Identifier: MIT

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// twoLanes is a run of one cell in which the second lane takes half the time of the first
func twoLanes(loads map[string]float64) (*runMeta, []requestRecord, []cellRecord, []blockRecord) {
	meta := &runMeta{Lanes: []lane{{Name: "base"}, {Name: "new"}}, Cases: []string{"invoice"}, Clients: []int{1},
		Params: map[string]string{"blocks": "4", "max_load": "2"}}
	var requests []requestRecord
	var cells []cellRecord
	var blocks []blockRecord
	for block := 1; block <= 4; block++ {
		for _, l := range []struct {
			name    string
			latency float64
			count   int
		}{{"base", 100, 10}, {"new", 50, 20}} {
			for range l.count {
				requests = append(requests, requestRecord{Block: block, Lane: l.name, Case: "invoice", Clients: 1,
					LatencyMs: l.latency + float64(block), Bytes: 1000})
			}
			cells = append(cells, cellRecord{Block: block, Lane: l.name, Case: "invoice", Clients: 1, Seconds: 1,
				Requests: l.count})
			load := 1.0
			if block == 3 && loads[l.name] > 0 {
				load = loads[l.name]
			}
			blocks = append(blocks, blockRecord{Block: block, Lane: l.name, LoadAverage: load})
		}
	}
	return meta, requests, cells, blocks
}

func TestPerformance_NoVerdictForALoadedBlock(t *testing.T) {
	var quiet report
	meta, requests, cells, blocks := twoLanes(nil)
	assert.Equal(t, 1, performance(&quiet, meta, requests, cells, blocks), "control: a quiet run has its verdict")
	assert.Contains(t, quiet.md.String(), "| faster |")

	for _, name := range []string{"base", "new"} {
		var loaded report
		meta, requests, cells, blocks = twoLanes(map[string]float64{name: 7.25})
		assert.Zero(t, performance(&loaded, meta, requests, cells, blocks), "a loaded block of %s", name)
		assert.NotContains(t, loaded.md.String(), "| faster |")
		assert.Contains(t, loaded.md.String(), "7.25", "each block's load is printed")
	}
}

func TestSettle_WaitsForTheLoadToFall(t *testing.T) {
	loads := []float64{9, 5, 1.5, 9}
	read := func() (float64, error) { load := loads[0]; loads = loads[1:]; return load, nil }
	load, err := settle(read, 2, time.Minute, time.Millisecond)
	assert.NoError(t, err)
	assert.Equal(t, 1.5, load)

	load, err = settle(func() (float64, error) { return 9, nil }, 2, 5*time.Millisecond, time.Millisecond)
	assert.NoError(t, err)
	assert.Equal(t, 9.0, load, "a host that stays loaded is measured, and gets no verdict")
}

func TestPerformance_NoVerdictForALoadedCell(t *testing.T) {
	for _, name := range []string{"base", "new"} {
		var r report
		meta, requests, cells, blocks := twoLanes(nil)
		for i := range cells {
			if cells[i].Block == 3 && cells[i].Lane == name {
				cells[i].OtherCPUs = 6.5
			}
		}
		assert.Zero(t, performance(&r, meta, requests, cells, blocks), "a loaded cell of %s", name)
		assert.Contains(t, r.md.String(), "no verdict: load")
		assert.Contains(t, r.md.String(), "6.50")
	}
}

func TestReport_AAWithALoadedLaneIsInconclusive(t *testing.T) {
	meta, requests, cells, blocks := twoLanes(map[string]float64{"new": 7})
	meta.AA = true
	dir := t.TempDir()
	require.NoError(t, writeJSON(filepath.Join(dir, "meta.json"), meta))
	writeLines(t, filepath.Join(dir, "requests.jsonl"), requests)
	writeLines(t, filepath.Join(dir, "cells.jsonl"), cells)
	writeLines(t, filepath.Join(dir, "blocks.jsonl"), blocks)

	assert.ErrorContains(t, writeReport(&options{out: dir}), "inconclusive")
	md, err := os.ReadFile(filepath.Join(dir, "report.md"))
	require.NoError(t, err)
	assert.Contains(t, string(md), "A/A control: inconclusive")
}

func writeLines[T any](t *testing.T, path string, records []T) {
	var data []byte
	for _, r := range records {
		line, err := json.Marshal(r)
		require.NoError(t, err)
		data = append(append(data, line...), '\n')
	}
	require.NoError(t, os.WriteFile(path, data, 0o600))
}

func TestEstimate_IncludesTheWaitForTheLoad(t *testing.T) {
	o := &options{minTime: time.Second, maxTime: 2 * time.Second}
	assert.Contains(t, estimate(o, 60, 6), "between 1m0s and 32m0s")
}

func TestOtherCPUs_LeavesTheMeasurementOut(t *testing.T) {
	// user nice system idle iowait irq softirq steal guest guest_nice
	busy, err := parseBusy("cpu  100 10 50 9999 888 5 15 20 30 0\ncpu0 1 1 1 1 1 1 1 1 1 1\n")
	require.NoError(t, err)
	assert.InDelta(t, 2.0, busy, 1e-9)
	assert.InDelta(t, 3.0, otherCPUs(100, 70, 10), 1e-9)
	assert.Zero(t, otherCPUs(10, 11, 10))
	_, err = parseBusy("intr 1\n")
	assert.Error(t, err)
}

// aaRun writes the report of an A/A run and returns what the command would fail with
func aaRun(t *testing.T, change func(*runMeta, *[]requestRecord, *[]cellRecord)) error {
	meta, requests, cells, blocks := twoLanes(nil)
	meta.AA = true
	change(meta, &requests, &cells)
	dir := t.TempDir()
	require.NoError(t, writeJSON(filepath.Join(dir, "meta.json"), meta))
	writeLines(t, filepath.Join(dir, "requests.jsonl"), requests)
	writeLines(t, filepath.Join(dir, "cells.jsonl"), cells)
	writeLines(t, filepath.Join(dir, "blocks.jsonl"), blocks)
	return writeReport(&options{out: dir})
}

func TestReport_AAPassesOnlyIfEveryCellCouldGetAVerdict(t *testing.T) {
	assert.NoError(t, aaRun(t, func(*runMeta, *[]requestRecord, *[]cellRecord) {}), "control")

	for name, change := range map[string]func(*runMeta, *[]requestRecord, *[]cellRecord){
		"a failed request": func(_ *runMeta, requests *[]requestRecord, cells *[]cellRecord) {
			(*requests)[0].Error = "boom"
			(*cells)[0].Errors = 1
		},
		"fewer than 4 blocks": func(_ *runMeta, requests *[]requestRecord, cells *[]cellRecord) {
			*requests = slices.DeleteFunc(*requests, func(r requestRecord) bool { return r.Block == 4 })
			*cells = slices.DeleteFunc(*cells, func(c cellRecord) bool { return c.Block == 4 })
		},
		"a cell never measured": func(meta *runMeta, _ *[]requestRecord, _ *[]cellRecord) {
			meta.Clients = append(meta.Clients, 4)
		},
		"one lane": func(meta *runMeta, _ *[]requestRecord, _ *[]cellRecord) {
			meta.Lanes = meta.Lanes[:1]
		},
	} {
		assert.ErrorContains(t, aaRun(t, change), "inconclusive", name)
	}
}
