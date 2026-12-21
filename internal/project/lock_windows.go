// SPDX-License-Identifier: MIT OR Apache-2.0

//go:build windows

package project

import (
	"errors"
	"os"
	"syscall"
)

// errorSharingViolation is ERROR_SHARING_VIOLATION: another handle denies the access asked for.
const errorSharingViolation syscall.Errno = 32

// errorWriteProtect is ERROR_WRITE_PROTECT: the medium is write-protected.
const errorWriteProtect syscall.Errno = 19

// tryLock opens a file without waiting, so that readers share it and a changer has it alone.
func tryLock(path string, exclusive bool) (func(), error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	access, share := uint32(syscall.GENERIC_READ), uint32(syscall.FILE_SHARE_READ)
	if exclusive {
		access, share = syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0
	}
	h, err := syscall.CreateFile(name, access, share, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		if errors.Is(err, errorSharingViolation) {
			return nil, errBusy
		}
		return nil, err
	}
	return func() { syscall.CloseHandle(h) }, nil
}

// readOnly says whether an error means that a place cannot be written.
func readOnly(err error) bool {
	return errors.Is(err, os.ErrPermission) || errors.Is(err, errorWriteProtect)
}
