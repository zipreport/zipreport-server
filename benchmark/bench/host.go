// SPDX-License-Identifier: MIT

package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// userHz is the unit of /proc/stat on every Linux architecture.
const userHz = 100

// parseBusy is the CPU time all processes of the host have used, in seconds: idle and iowait are left out, and guest
// time is already part of user time.
func parseBusy(stat string) (float64, error) {
	line, _, _ := strings.Cut(stat, "\n")
	f := strings.Fields(line)
	if len(f) < 9 || f[0] != "cpu" {
		return 0, errors.New("/proc/stat has no cpu line")
	}
	ticks := 0.0
	for _, i := range []int{1, 2, 3, 6, 7, 8} { // user nice system irq softirq steal
		v, err := strconv.ParseFloat(f[i], 64)
		if err != nil {
			return 0, fmt.Errorf("/proc/stat: %w", err)
		}
		ticks += v
	}
	return ticks / userHz, nil
}

// hostCPU is the CPU time used so far by the whole host, and by this process.
func hostCPU() (busy, own float64, err error) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, err
	}
	if busy, err = parseBusy(string(data)); err != nil {
		return 0, 0, err
	}
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		return 0, 0, err
	}
	return busy, float64(usage.Utime.Nano()+usage.Stime.Nano()) / 1e9, nil
}

// otherCPUs is how many CPUs something else kept busy: what the host used, less what the measurement itself used.
func otherCPUs(busy, measured, seconds float64) float64 {
	return max(0, busy-measured) / seconds
}
