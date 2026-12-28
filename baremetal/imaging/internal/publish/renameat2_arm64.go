//go:build linux && arm64

package publish

// sysRenameat2 is the Linux arm64 syscall number for renameat2(2).
const sysRenameat2 uintptr = 276
