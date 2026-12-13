//go:build !windows

package zotero

import (
	"errors"
	"syscall"
)

// isRefused reports whether err is a connection the peer actively refused.
func isRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED)
}
