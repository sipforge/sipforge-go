//go:build darwin || linux

package performance_test

import (
	"runtime"
	"syscall"
)

func sampleProcessUsage() processUsage {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		return processUsage{Resident: currentResidentBytes()}
	}
	peak := uint64(usage.Maxrss)
	if runtime.GOOS == "linux" {
		peak *= 1024 // Linux reports KiB. Darwin reports bytes.
	}
	return processUsage{
		CPUTimeNS: new(usage.Utime.Nano() + usage.Stime.Nano()),
		Resident:  currentResidentBytes(), PeakResident: &peak,
	}
}
