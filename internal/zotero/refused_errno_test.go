//go:build !windows

package zotero

import "syscall"

func refusedErrno() error { return syscall.ECONNREFUSED }
