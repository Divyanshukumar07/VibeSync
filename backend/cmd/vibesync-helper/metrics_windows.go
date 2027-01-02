//go:build windows

package main

import (
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type processMemoryCounters struct {
	CB                         uint32
	PageFaultCount             uint32
	PeakWorkingSetSize         uintptr
	WorkingSetSize             uintptr
	QuotaPeakPagedPoolUsage    uintptr
	QuotaPagedPoolUsage        uintptr
	QuotaPeakNonPagedPoolUsage uintptr
	QuotaNonPagedPoolUsage     uintptr
	PagefileUsage              uintptr
	PeakPagefileUsage          uintptr
}

var (
	kernel32Mod               = windows.NewLazySystemDLL("kernel32.dll")
	procK32GetProcessMemInfo  = kernel32Mod.NewProc("K32GetProcessMemoryInfo")
)

// osMetricsSampler measures real Windows process CPU% (GetProcessTimes delta) and
// physical WorkingSet RAM bytes (K32GetProcessMemoryInfo). Zero estimates or placeholders.
type osMetricsSampler struct {
	mu       sync.Mutex
	havePrev bool
	prevWall time.Time
	prevCPU  int64 // 100ns intervals (kernel + user)
	numCPU   float64
}

func newOSMetricsSampler() *osMetricsSampler {
	n := runtime.NumCPU()
	if n < 1 {
		n = 1
	}
	s := &osMetricsSampler{numCPU: float64(n)}
	if cpu, ok := readSelfCPUTime100ns(); ok {
		s.havePrev = true
		s.prevWall = time.Now()
		s.prevCPU = cpu
	}
	return s
}

func filetimeTo100ns(ft windows.Filetime) int64 {
	return int64(uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime))
}

func readSelfCPUTime100ns() (int64, bool) {
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(windows.CurrentProcess(), &created, &exited, &kernel, &user); err != nil {
		return 0, false
	}
	return filetimeTo100ns(kernel) + filetimeTo100ns(user), true
}

func readSelfWorkingSetBytes() uint64 {
	var pmc processMemoryCounters
	pmc.CB = uint32(unsafe.Sizeof(pmc))
	r1, _, _ := procK32GetProcessMemInfo.Call(
		uintptr(windows.CurrentProcess()),
		uintptr(unsafe.Pointer(&pmc)),
		uintptr(pmc.CB),
	)
	if r1 == 0 {
		return 0
	}
	return uint64(pmc.WorkingSetSize)
}

func (s *osMetricsSampler) sample(now time.Time) (cpuPct *float64, workingSet uint64) {
	workingSet = readSelfWorkingSetBytes()
	curCPU, ok := readSelfCPUTime100ns()
	if !ok {
		return nil, workingSet
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.havePrev {
		s.havePrev = true
		s.prevWall = now
		s.prevCPU = curCPU
		return nil, workingSet
	}
	wallSec := now.Sub(s.prevWall).Seconds()
	if wallSec < 0.05 {
		return nil, workingSet
	}
	if curCPU < s.prevCPU {
		// Counter reset/wrap guard: re-baseline instead of emitting a bogus delta.
		s.prevWall = now
		s.prevCPU = curCPU
		return nil, workingSet
	}
	cpuSec := float64(curCPU-s.prevCPU) / 1e7
	s.prevWall = now
	s.prevCPU = curCPU
	pct := (cpuSec / (wallSec * s.numCPU)) * 100.0
	if pct < 0 {
		pct = 0
	} else if pct > 100 {
		pct = 100
	}
	return &pct, workingSet
}
