// Package testenv stands in for Go's internal/testenv in the copied tests.
package testenv

// Builder returns the name of the Go build machine, which is never set here.
func Builder() string { return "" }
