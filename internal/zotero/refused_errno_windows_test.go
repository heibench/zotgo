//go:build windows

package zotero

func refusedErrno() error { return wsaeconnrefused }
