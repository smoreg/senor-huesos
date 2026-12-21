// SPDX-License-Identifier: MIT OR Apache-2.0

package project

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// The files in a project's history folder that huesos processes lock to take turns: whoever
// wants the lock passes the gate first.
const (
	LockFile = "lock"
	GateFile = "gate"
)

// LockWait is how long a command waits for other huesos processes to finish with a project.
var LockWait = 2 * time.Minute

// errBusy is what a lock attempt gives while another holder keeps the project.
var errBusy = errors.New("the project is in use")

// ErrReadOnly is what Lock gives for a project to change in a folder that cannot be written.
var ErrReadOnly = errors.New("its folder cannot be written")

// Lock takes a turn on a project folder among huesos processes: one that changes the project
// works alone, ones that only read it share their turn. unlock ends the turn; so does the
// process's end. A change that waits for its turn keeps the gate shut, so that readers coming
// one after another cannot hold it off for good. Reading a folder that has no history yet takes
// no turn: nothing has saved there through huesos. Nor does reading one where the lock cannot
// be made: what cannot be written can still be looked at.
func Lock(dir string, change bool) (unlock func(), err error) {
	hist := filepath.Join(dir, HistoryDir)
	if !change {
		if _, err := os.Stat(hist); err != nil {
			return func() {}, nil
		}
	}
	if err = os.MkdirAll(hist, 0o755); err == nil {
		deadline := time.Now().Add(LockWait)
		var gate func()
		if gate, err = waitLock(filepath.Join(hist, GateFile), change, deadline); err == nil {
			unlock, err = waitLock(filepath.Join(hist, LockFile), change, deadline)
			gate()
		}
	}
	switch {
	case readOnly(err) && !change:
		return func() {}, nil
	case readOnly(err):
		return nil, fmt.Errorf("%s cannot be changed: %w", dir, ErrReadOnly)
	case errors.Is(err, errBusy):
		return nil, fmt.Errorf("another huesos has been using %s for %v; nothing was done, run this again", dir, LockWait)
	}
	return unlock, err
}

// waitLock tries for a lock until it gets it or the deadline passes.
func waitLock(path string, exclusive bool, deadline time.Time) (func(), error) {
	for wait := time.Millisecond; ; wait = min(2*wait, 50*time.Millisecond) {
		unlock, err := tryLock(path, exclusive)
		if !errors.Is(err, errBusy) || time.Now().After(deadline) {
			return unlock, err
		}
		time.Sleep(wait)
	}
}
