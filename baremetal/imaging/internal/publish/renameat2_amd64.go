//go:build linux && amd64

package publish

// sysRenameat2 is the Linux x86_64 syscall number for renameat2(2).
const sysRenameat2 uintptr = 316
