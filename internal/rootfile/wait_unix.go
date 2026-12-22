//go:build unix

package rootfile

import "syscall"

// dontWait makes opening a pipe return at once. For files it changes nothing.
const dontWait = syscall.O_NONBLOCK
