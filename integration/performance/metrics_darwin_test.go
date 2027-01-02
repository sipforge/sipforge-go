package performance_test

// Rusage provides peak resident bytes on Darwin. The current resident set is
// unavailable through the portable Go process usage interface.
func currentResidentBytes() *uint64 {
	return nil
}
