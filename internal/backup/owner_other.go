//go:build !unix

package backup

func adopt(string, string) error { return nil }
