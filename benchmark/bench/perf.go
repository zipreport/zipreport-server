// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type requestRecord struct {
	Block     int     `json:"block"`
	Lane      string  `json:"lane"`
	Case      string  `json:"case"`
	Clients   int     `json:"clients"`
	StartMs   float64 `json:"start_ms"` // since the cell began
	LatencyMs float64 `json:"latency_ms"`
	Status    int     `json:"status"`
	Bytes     int     `json:"bytes"`
	Error     string  `json:"error,omitempty"`
}

type cellRecord struct {
	Block    int     `json:"block"`
	Lane     string  `json:"lane"`
	Case     string  `json:"case"`
	Clients  int     `json:"clients"`
	Seconds  float64 `json:"seconds"`
	Requests int     `json:"requests"`
	Errors   int     `json:"errors"`
	CPUUsec  int64   `json:"cpu_usec"`
	// CPUs busy on the host during the cell, without the measured container and the load generator
	OtherCPUs float64 `json:"other_cpus"`
}

type blockRecord struct {
	Block       int     `json:"block"`
	Lane        string  `json:"lane"`
	StartupMs   float64 `json:"startup_ms"`
	PeakMemory  int64   `json:"peak_memory_bytes"`
	LoadAverage float64 `json:"load_average_before"`
}

type runMeta struct {
	Started string            `json:"started"`
	Quick   bool              `json:"quick"`
	AA      bool              `json:"aa"`
	Seed    uint64            `json:"seed"`
	Lanes   []lane            `json:"lanes"`
	Images  map[string]string `json:"images"`
	Cases   []string          `json:"cases"`
	Clients []int             `json:"clients"`
	Params  map[string]string `json:"params"`
	Host    map[string]string `json:"host"`
	// Docker dropped --cpuset-cpus for the servers
	Unpinned bool `json:"servers_unpinned,omitempty"`
}

func parseCPUList(s string) ([]int, error) {
	var out []int
	for _, part := range strings.Split(strings.TrimSpace(s), ",") {
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := strconv.Atoi(lo)
		if err != nil {
			return nil, fmt.Errorf("invalid CPU list %q", s)
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil || b < a {
				return nil, fmt.Errorf("invalid CPU list %q", s)
			}
		}
		for i := a; i <= b; i++ {
			out = append(out, i)
		}
	}
	return out, nil
}

func loadAverage() (float64, error) {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, err
	}
	return strconv.ParseFloat(strings.Fields(string(data))[0], 64)
}

func onlineCPUs() ([]int, error) {
	data, err := os.ReadFile("/sys/devices/system/cpu/online")
	if err != nil {
		return nil, err
	}
	return parseCPUList(string(data))
}

const (
	defaultMaxLoad = 2.0
	settlePatience = 5 * time.Minute
	settleStep     = 5 * time.Second
)

// settle waits, for at most patience, until the load is at or below the limit, and returns the last one read.
func settle(read func() (float64, error), limit float64, patience, step time.Duration) (float64, error) {
	for end := time.Now().Add(patience); ; time.Sleep(step) {
		load, err := read()
		if err != nil || load <= limit || !time.Now().Before(end) {
			return load, err
		}
	}
}

// checkHost refuses a machine on which the measurement would mean little.
func checkHost(o *options) error {
	online, err := onlineCPUs()
	if err != nil {
		return err
	}
	if len(online) < o.minCPUs {
		return fmt.Errorf("%d CPUs online, fewer than -min-cpus %d", len(online), o.minCPUs)
	}
	load, err := loadAverage()
	if err != nil {
		return err
	}
	if load > o.maxLoad {
		return fmt.Errorf("load average %.2f is above -max-load %.2f", load, o.maxLoad)
	}
	if o.loadCPUs == "" {
		return nil
	}
	servers, err := parseCPUList(o.cpuset)
	if err != nil {
		return err
	}
	generator, err := parseCPUList(o.loadCPUs)
	if err != nil {
		return err
	}
	for _, cpu := range generator {
		data, err := os.ReadFile(fmt.Sprintf("/sys/devices/system/cpu/cpu%d/topology/thread_siblings_list", cpu))
		if err != nil {
			return fmt.Errorf("load CPU %d: %w", cpu, err)
		}
		siblings, err := parseCPUList(string(data))
		if err != nil {
			return err
		}
		for _, s := range siblings {
			if slices.Contains(servers, s) {
				return fmt.Errorf("load CPU %d shares a core with server CPU %d: change -load-cpus or -cpuset", cpu, s)
			}
		}
	}
	return nil
}

// pin re-executes the program under taskset, so that every thread of the load generator stays off the server's CPUs.
func pin(o *options) error {
	const marker = "BENCH_PINNED"
	if o.loadCPUs == "" || os.Getenv(marker) != "" {
		return nil
	}
	taskset, err := exec.LookPath("taskset")
	if err != nil {
		return errors.New("taskset is not installed; pass -load-cpus= to run unpinned")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	argv := append([]string{taskset, "-c", o.loadCPUs, self}, os.Args[1:]...)
	return syscall.Exec(taskset, argv, append(os.Environ(), marker+"=1"))
}

func hostInfo() map[string]string {
	info := map[string]string{}
	if data, err := os.ReadFile("/proc/cpuinfo"); err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if name, value, ok := strings.Cut(line, ":"); ok && strings.TrimSpace(name) == "model name" {
				info["cpu"] = strings.TrimSpace(value)
				break
			}
		}
	}
	if online, err := onlineCPUs(); err == nil {
		info["cpus"] = strconv.Itoa(len(online))
	}
	if data, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		info["kernel"] = strings.TrimSpace(string(data))
	}
	if v, err := docker(context.Background(), "version", "--format", "{{.Server.Version}}"); err == nil {
		info["docker"] = v
	}
	return info
}

// estimate is how long the run will take.
func estimate(o *options, measurements, blocks int) string {
	// each block may first wait for the load to fall
	return fmt.Sprintf("%d measurements, between %s and %s plus warm-up, with up to %s of waiting for the load in each "+
		"of %d blocks", measurements, (time.Duration(measurements) * o.minTime).Round(time.Second),
		(time.Duration(measurements)*o.maxTime + time.Duration(blocks)*settlePatience).Round(time.Second),
		settlePatience, blocks)
}

// blockOrder alternates the lane order, so that a drift of the machine falls on every lane: A B C, C B A, C B A, ...
func blockOrder(lanes []lane, block int) []lane {
	out := slices.Clone(lanes)
	if block%2 == 1 {
		slices.Reverse(out)
	}
	return out
}

type cell struct {
	c       benchCase
	clients int
}

// closedLoop runs one cell: each client sends its next request when the previous one is answered.
func closedLoop(o *options, s *server, req *request, clients int, record func(start, latency time.Duration, status, size int, err error)) time.Duration {
	start := time.Now()
	var mu sync.Mutex
	done := 0
	var wg sync.WaitGroup
	for range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				mu.Lock()
				elapsed, enough := time.Since(start), done >= o.minRequests
				mu.Unlock()
				if elapsed >= o.maxTime || (enough && elapsed >= o.minTime) {
					return
				}
				sent := time.Now()
				status, pdf, err := s.render(req)
				latency := time.Since(sent)
				mu.Lock()
				done++
				record(sent.Sub(start), latency, status, len(pdf), err)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return time.Since(start)
}

func parallel(s *server, req *request, n int) error {
	errs := make(chan error, n)
	for range n {
		go func() {
			_, _, err := s.render(req)
			errs <- err
		}()
	}
	var first error
	for range n {
		if err := <-errs; err != nil && first == nil {
			first = err
		}
	}
	return first
}

func runPerformance(o *options) error {
	clients, err := o.clientCounts()
	if err != nil {
		return err
	}
	lanes, err := o.loadLanes()
	if err != nil {
		return err
	}
	all, err := loadCases(o)
	if err != nil {
		return err
	}
	var cases []benchCase
	for _, c := range all {
		if len(o.cases) > 0 || (c.Timed && (!o.quick || c.Quick)) {
			cases = append(cases, c)
		}
	}
	if err := checkHost(o); err != nil {
		return err
	}
	if err := pin(o); err != nil {
		return err
	}
	if o.out == "" {
		o.out = filepath.Join(o.dir, "results", time.Now().UTC().Format("20060102-150405"))
	}
	corpus := filepath.Join(o.out, "corpus")
	if err := buildCorpus(o, cases, corpus); err != nil {
		return err
	}
	meta := runMeta{
		Started: time.Now().UTC().Format(time.RFC3339), Quick: o.quick, AA: o.aa, Seed: o.seed, Lanes: lanes,
		Images: map[string]string{}, Clients: clients, Host: hostInfo(),
		Params: map[string]string{
			"blocks": strconv.Itoa(o.blocks), "min_requests": strconv.Itoa(o.minRequests),
			"min_time": o.minTime.String(), "max_time": o.maxTime.String(), "warmup": strconv.Itoa(o.warmup),
			"cpus": strconv.Itoa(o.cpus), "cpuset": o.cpuset, "memory": o.memory, "shm_size": o.shmSize,
			"concurrency": strconv.Itoa(o.concurrency), "load_cpus": o.loadCPUs,
			"max_load": strconv.FormatFloat(o.maxLoad, 'g', -1, 64),
		},
	}
	for _, c := range cases {
		meta.Cases = append(meta.Cases, c.Name)
	}
	for _, l := range lanes {
		if meta.Images[l.Name], err = imageID(l.Image); err != nil {
			return err
		}
	}
	if err := writeJSON(filepath.Join(o.out, "meta.json"), meta); err != nil {
		return err
	}
	perCell := len(lanes) * o.blocks * len(cases) * len(clients)
	fmt.Printf("results in %s\n%s\n", o.out, estimate(o, perCell, len(lanes)*o.blocks))

	open := func(name string) (*json.Encoder, func(), error) {
		f, err := os.Create(filepath.Join(o.out, name))
		if err != nil {
			return nil, nil, err
		}
		return json.NewEncoder(f), func() { _ = f.Close() }, nil
	}
	requests, closeRequests, err := open("requests.jsonl")
	if err != nil {
		return err
	}
	defer closeRequests()
	cells, closeCells, err := open("cells.jsonl")
	if err != nil {
		return err
	}
	defer closeCells()
	blocks, closeBlocks, err := open("blocks.jsonl")
	if err != nil {
		return err
	}
	defer closeBlocks()

	for block := range o.blocks {
		for _, l := range blockOrder(lanes, block) {
			// the cell order depends on the block only: every lane of a block runs the same sequence,
			// without the cases that are not for it
			random := rand.New(rand.NewPCG(o.seed, uint64(block)))
			var order []cell
			for _, c := range cases {
				for _, n := range clients {
					order = append(order, cell{c, n})
				}
			}
			random.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
			order = slices.DeleteFunc(order, func(x cell) bool { return !x.c.runsOn(l) })
			if len(order) == 0 {
				continue
			}
			unpinned, err := runBlock(o, l, block, order, corpus, requests, cells, blocks)
			if err != nil {
				return fmt.Errorf("block %d, lane %s: %w", block+1, l.Name, err)
			}
			if unpinned && !meta.Unpinned {
				meta.Unpinned = true
				fmt.Println("WARNING: Docker dropped --cpuset-cpus: the servers are not pinned")
				if err := writeJSON(filepath.Join(o.out, "meta.json"), meta); err != nil {
					return err
				}
			}
		}
	}
	fmt.Println("done:", o.out)
	return nil
}

func runBlock(o *options, l lane, block int, order []cell, corpus string, requests, cells, blocks *json.Encoder) (unpinned bool, err error) {
	// the block before leaves its own load behind: give it time to go
	load, err := settle(loadAverage, o.maxLoad, settlePatience, settleStep)
	if err != nil {
		return false, err
	}
	fmt.Printf("block %d %-18s load %.2f\n", block+1, l.Name, load)
	first, err := caseRequest(order[0].c, corpus)
	if err != nil {
		return unpinned, err
	}
	for _, x := range order { // the same case starts every container
		if x.c.Name == "invoice" {
			if first, err = caseRequest(x.c, corpus); err != nil {
				return unpinned, err
			}
		}
	}
	s, err := startLane(o, l, o.out)
	if err != nil {
		return unpinned, err
	}
	defer s.stop()
	unpinned = s.unpinned
	startup, err := s.waitFirstPDF(first)
	if err != nil {
		return unpinned, err
	}
	// twice the concurrency at once, so that every worker exists
	if err := parallel(s, first, 2*o.concurrency); err != nil {
		return unpinned, fmt.Errorf("warm-up: %w", err)
	}
	for _, x := range order {
		req, err := caseRequest(x.c, corpus)
		if err != nil {
			return unpinned, err
		}
		for range o.warmup {
			if _, _, err := s.render(req); err != nil {
				fmt.Printf("warm-up of %s failed: %v\n", x.c.Name, err)
				break
			}
		}
		before, err := s.cpuUsec()
		if err != nil {
			return unpinned, err
		}
		busyBefore, ownBefore, err := hostCPU()
		if err != nil {
			return unpinned, err
		}
		record := cellRecord{Block: block + 1, Lane: l.Name, Case: x.c.Name, Clients: x.clients}
		var writeErr error
		elapsed := closedLoop(o, s, req, x.clients, func(start, latency time.Duration, status, size int, err error) {
			r := requestRecord{Block: block + 1, Lane: l.Name, Case: x.c.Name, Clients: x.clients,
				StartMs: ms(start), LatencyMs: ms(latency), Status: status, Bytes: size}
			record.Requests++
			if err != nil {
				r.Error = err.Error()
				record.Errors++
			}
			writeErr = errors.Join(writeErr, requests.Encode(r))
		})
		busyAfter, ownAfter, err := hostCPU()
		if err != nil {
			return unpinned, err
		}
		after, err := s.cpuUsec()
		if err != nil {
			return unpinned, err
		}
		record.Seconds, record.CPUUsec = elapsed.Seconds(), after-before
		record.OtherCPUs = otherCPUs(busyAfter-busyBefore, ownAfter-ownBefore+float64(record.CPUUsec)/1e6, record.Seconds)
		if err := errors.Join(writeErr, cells.Encode(record)); err != nil {
			return unpinned, err
		}
		fmt.Printf("block %d %-18s %-12s %d clients: %4d requests, %d errors, %.1f/s, %.1f other CPUs busy\n",
			block+1, l.Name, x.c.Name, x.clients, record.Requests, record.Errors,
			float64(record.Requests-record.Errors)/record.Seconds, record.OtherCPUs)
	}
	peakText, err := s.cat("/sys/fs/cgroup/memory.peak")
	if err != nil {
		return unpinned, err
	}
	peak, err := strconv.ParseInt(peakText, 10, 64)
	if err != nil {
		return unpinned, err
	}
	return unpinned, blocks.Encode(blockRecord{Block: block + 1, Lane: l.Name, StartupMs: ms(startup), PeakMemory: peak, LoadAverage: load})
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
