// SPDX-License-Identifier: MIT

// Command bench compares render servers that speak POST /v2/render: how fast they are and what they print.
// It needs Docker; see README.md in the parent directory.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type options struct {
	dir   string // benchmark directory: lanes.json, corpus/, results/
	out   string // results directory of this run
	quick bool
	aa    bool
	lanes list
	cases list
	image list // lane=reference overrides

	clients     string
	blocks      int
	minRequests int
	minTime     time.Duration
	maxTime     time.Duration
	warmup      int
	seed        uint64

	cpus        int
	cpuset      string
	memory      string
	shmSize     string
	concurrency int
	loadCPUs    string
	maxLoad     float64
	minCPUs     int
	toolsImage  string
}

type list []string

func (l *list) String() string { return strings.Join(*l, ",") }
func (l *list) Set(v string) error {
	*l = append(*l, strings.Split(v, ",")...)
	return nil
}

func parseFlags(command string, args []string) (*options, error) {
	o := &options{}
	fs := flag.NewFlagSet("bench "+command, flag.ContinueOnError)
	fs.StringVar(&o.dir, "dir", defaultDir(), "benchmark directory with lanes.json and corpus/")
	fs.StringVar(&o.out, "out", "", "results directory (run: a new one; quality, report: the newest)")
	fs.BoolVar(&o.quick, "quick", false, "smoke run: two cases, one block, no verdicts")
	fs.BoolVar(&o.aa, "aa", false, "control run: the first lane against itself")
	fs.Var(&o.lanes, "lanes", "lanes to run (default: all)")
	fs.Var(&o.cases, "cases", "cases (default: the timed cases for run, all for quality)")
	fs.Var(&o.image, "image", "lane=image reference, repeatable")
	fs.StringVar(&o.clients, "clients", "", "closed-loop client counts (default 1,4,8; quick 1,4)")
	fs.IntVar(&o.blocks, "blocks", 0, "blocks per lane (default 4; quick 1)")
	fs.IntVar(&o.minRequests, "min-requests", 0, "requests per cell at least (default 30; quick 10)")
	fs.DurationVar(&o.minTime, "min-time", 0, "cell length at least (default 10s; quick 5s)")
	fs.DurationVar(&o.maxTime, "max-time", 0, "cell length at most (default 60s; quick 20s)")
	fs.IntVar(&o.warmup, "warmup", 0, "requests before each cell (default 5; quick 3)")
	fs.Uint64Var(&o.seed, "seed", 1, "seed of the cell order")
	fs.IntVar(&o.cpus, "cpus", 8, "docker --cpus of a server")
	fs.StringVar(&o.cpuset, "cpuset", "0-7", "docker --cpuset-cpus of a server")
	fs.StringVar(&o.memory, "memory", "8g", "docker --memory of a server")
	fs.StringVar(&o.shmSize, "shm-size", "1g", "docker --shm-size of a server")
	fs.IntVar(&o.concurrency, "concurrency", 8, "zipReport.concurrency of a server")
	fs.StringVar(&o.loadCPUs, "load-cpus", "8-9", "CPUs the load generator is pinned to; empty: not pinned")
	fs.Float64Var(&o.maxLoad, "max-load", defaultMaxLoad, "refuse to run above this load average")
	fs.IntVar(&o.minCPUs, "min-cpus", 10, "refuse to run with fewer CPUs")
	fs.StringVar(&o.toolsImage, "tools-image", "zipreport-bench-tools:local", "image with poppler-utils and qpdf")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	def := func(v *int, full, quick int) {
		if *v == 0 {
			*v = full
			if o.quick {
				*v = quick
			}
		}
	}
	def(&o.blocks, 4, 1)
	def(&o.minRequests, 30, 10)
	def(&o.warmup, 5, 3)
	if o.clients == "" {
		o.clients = "1,4,8"
		if o.quick {
			o.clients = "1,4"
		}
	}
	if o.minTime == 0 {
		o.minTime = 10 * time.Second
		if o.quick {
			o.minTime = 5 * time.Second
		}
	}
	if o.maxTime == 0 {
		o.maxTime = 60 * time.Second
		if o.quick {
			o.maxTime = 20 * time.Second
		}
	}
	return o, nil
}

func defaultDir() string {
	if _, err := os.Stat("lanes.json"); err == nil {
		return "."
	}
	return "benchmark"
}

func (o *options) clientCounts() ([]int, error) {
	var out []int
	for _, s := range strings.Split(o.clients, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || n < 1 {
			return nil, fmt.Errorf("invalid -clients %q", o.clients)
		}
		out = append(out, n)
	}
	return out, nil
}

// lane is one server under test.
type lane struct {
	Name       string         `json:"name"`
	Image      string         `json:"image"`
	DockerArgs []string       `json:"docker_args,omitempty"`
	ZipReport  map[string]any `json:"zip_report,omitempty"` // merged into the server's zipReport section
}

func (o *options) loadLanes() ([]lane, error) {
	data, err := os.ReadFile(filepath.Join(o.dir, "lanes.json"))
	if err != nil {
		return nil, err
	}
	var file struct {
		Lanes []lane `json:"lanes"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("lanes.json: %w", err)
	}
	lanes := file.Lanes
	for _, override := range o.image {
		name, ref, ok := strings.Cut(override, "=")
		i := slices.IndexFunc(lanes, func(l lane) bool { return l.Name == name })
		if !ok || i < 0 {
			return nil, fmt.Errorf("-image %q: want lane=reference", override)
		}
		lanes[i].Image = ref
	}
	if o.aa {
		a := lanes[0]
		b := a
		b.Name = a.Name + "-aa"
		return []lane{a, b}, nil
	}
	if len(o.lanes) > 0 {
		lanes = slices.DeleteFunc(lanes, func(l lane) bool { return !slices.Contains(o.lanes, l.Name) })
	}
	if len(lanes) == 0 {
		return nil, errors.New("no lanes selected")
	}
	return lanes, nil
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: bench corpus|run|quality|report [flags]")
	}
	command := args[0]
	o, err := parseFlags(command, args[1:])
	if err != nil {
		return err
	}
	switch command {
	case "corpus":
		if o.out == "" {
			o.out = filepath.Join(o.dir, "results", "corpus")
		}
		cases, err := loadCases(o)
		if err != nil {
			return err
		}
		return buildCorpus(o, cases, o.out)
	case "run":
		return runPerformance(o)
	case "quality":
		return runQuality(o)
	case "report":
		return writeReport(o)
	}
	return fmt.Errorf("unknown command %q", command)
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "bench:", err)
		os.Exit(1)
	}
}

// resultsDir is -out, or the newest directory under results/.
func (o *options) resultsDir() (string, error) {
	if o.out != "" {
		return o.out, nil
	}
	matches, err := filepath.Glob(filepath.Join(o.dir, "results", "2*"))
	if err != nil || len(matches) == 0 {
		return "", errors.New("no results directory; run \"bench run\" first or pass -out")
	}
	slices.Sort(matches)
	return matches[len(matches)-1], nil
}

func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}
