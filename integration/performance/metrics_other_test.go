//go:build !darwin && !linux

package performance_test

func sampleProcessUsage() processUsage {
	return processUsage{}
}
