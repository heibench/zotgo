//go:build windows

package zotero

import (
	"errors"
	"syscall"
)

// isRefused reports whether err is a connection the peer actively refused.
// On Windows syscall.ECONNREFUSED is a value Go invents and never returns; a
// refused dial carries WSAECONNREFUSED, which the syscall package does not name.
func isRefused(err error) bool {
	return errors.Is(err, wsaeconnrefused)
}

const wsaeconnrefused syscall.Errno = 10061
