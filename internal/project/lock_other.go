// SPDX-License-Identifier: MIT OR Apache-2.0

//go:build !unix && !windows

package project

import (
	"errors"
	"os"
)

// tryLock takes no lock where the system has none to offer: one process per project there.
func tryLock(string, bool) (func(), error) { return func() {}, nil }

// readOnly says whether an error means that a place cannot be written.
func readOnly(err error) bool { return errors.Is(err, os.ErrPermission) }
