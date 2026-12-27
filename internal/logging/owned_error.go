package logging

// OwnedError preserves the standard joined error contract and keeps
// the library-selected primary cause available for observational classification.
type OwnedError struct {
	Primary, Secondary error
}

func (e *OwnedError) Error() string {
	if e.Secondary == nil {
		return e.Primary.Error()
	}
	return e.Primary.Error() + "\n" + e.Secondary.Error()
}

func (e *OwnedError) Unwrap() []error {
	if e.Secondary == nil {
		return []error{e.Primary}
	}
	return []error{e.Primary, e.Secondary}
}
