package httpapi

// ValidAccess is a route declaration's check (New refuses a route whose
// declaration fails it), for the external tests.
func ValidAccess(a Access) error { return a.valid() }
