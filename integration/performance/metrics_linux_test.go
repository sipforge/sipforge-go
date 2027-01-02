package performance_test

import (
	"os"
	"strconv"
	"strings"
)

func currentResidentBytes() *uint64 {
	data, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return nil
	}
	fields := strings.Fields(string(data))
	if len(fields) < 2 {
		return nil
	}
	pages, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil || pages > ^uint64(0)/uint64(os.Getpagesize()) {
		return nil
	}
	return new(pages * uint64(os.Getpagesize()))
}
