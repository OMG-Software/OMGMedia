//go:build !pretendonline

package online

// pretendIfBuiltTo does nothing in the program that people get. See pretend.go.
func pretendIfBuiltTo(*Manager) {}
