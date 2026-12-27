package text

// NewByteSet returns a set containing the literal bytes in literals.
func NewByteSet(literals string) ByteSet {
	var s ByteSet
	for i := range len(literals) {
		s.Add(literals[i])
	}
	return s
}

// ASCIILetters returns the set of uppercase and lowercase ASCII letters.
func ASCIILetters() ByteSet {
	var s ByteSet
	s.AddRange('A', 'Z'+1)
	s.AddRange('a', 'z'+1)
	return s
}

// ASCIIDigits returns the set of ASCII digits.
func ASCIIDigits() ByteSet {
	var s ByteSet
	s.AddRange('0', '9'+1)
	return s
}

// AddRange includes all bytes in the half-open interval [first, end).
// Empty intervals and values outside the byte domain have no effect.
func (s *ByteSet) AddRange(first, end int) {
	end = min(end, 256)
	for b := max(first, 0); b < end; b++ {
		s.Add(byte(b))
	}
}

// Remove excludes b from the set.
func (s *ByteSet) Remove(b byte) {
	s[b/64] &^= uint64(1) << (b % 64)
}

// RemoveRange excludes all bytes in the half-open interval [first, end).
// Empty intervals and values outside the byte domain have no effect.
func (s *ByteSet) RemoveRange(first, end int) {
	end = min(end, 256)
	for b := max(first, 0); b < end; b++ {
		s.Remove(byte(b))
	}
}

// Union returns a set containing each byte present in either input set.
func (s ByteSet) Union(other ByteSet) ByteSet {
	for i := range s {
		s[i] |= other[i]
	}
	return s
}

// Invert returns a set containing every byte absent from s.
func (s ByteSet) Invert() ByteSet {
	for i := range s {
		s[i] = ^s[i]
	}
	return s
}
