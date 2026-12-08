package policy

// MaxConnExceeded reports whether accepting one more connection would exceed
// max. A max of 0 means unlimited.
func MaxConnExceeded(current, max int) bool {
	return max != 0 && current+1 > max
}
