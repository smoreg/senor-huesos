// SPDX-License-Identifier: MIT OR Apache-2.0

//go:build unix

package project

import (
	"errors"
	"os"
	"syscall"
)

// tryLock locks a file without waiting: shared to read, exclusive to change.
func tryLock(path string, exclusive bool) (func(), error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil && !exclusive {
		if r, rerr := os.Open(path); rerr == nil { // a reader needs no more than to open it
			f, err = r, nil
		}
	}
	if err != nil {
		return nil, err
	}
	how := syscall.LOCK_SH
	if exclusive {
		how = syscall.LOCK_EX
	}
	for {
		err = syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, errBusy
		}
		return nil, err
	}
	return func() { f.Close() }, nil // closing the file ends the lock
}

// readOnly says whether an error means that a place cannot be written.
func readOnly(err error) bool {
	return errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EROFS)
}
