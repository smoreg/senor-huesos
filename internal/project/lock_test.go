// SPDX-License-Identifier: MIT OR Apache-2.0

package project

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// waits says whether a lock attempt is still waiting after a while, and gives the channel its
// result comes on.
func waits(t *testing.T, dir string, change bool) chan func() {
	t.Helper()
	got := make(chan func(), 1)
	go func() {
		unlock, err := Lock(dir, change)
		if err != nil {
			t.Error(err)
			unlock = func() {}
		}
		got <- unlock
	}()
	select {
	case unlock := <-got:
		unlock()
		t.Fatal("got its turn while another held the project")
	case <-time.After(100 * time.Millisecond):
	}
	return got
}

func turn(t *testing.T, got chan func()) {
	t.Helper()
	select {
	case unlock := <-got:
		unlock()
	case <-time.After(10 * time.Second):
		t.Fatal("never got its turn")
	}
}

func TestChangesTakeTurns(t *testing.T) {
	dir := t.TempDir()
	unlock, err := Lock(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	second := waits(t, dir, true)
	unlock()
	turn(t, second)
}

func TestReadersShareTheirTurn(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, HistoryDir), 0o755)
	a, err := Lock(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Lock(dir, false) // at once: readers do not wait for each other
	if err != nil {
		t.Fatal(err)
	}
	change := waits(t, dir, true)
	a()
	b()
	turn(t, change)

	unlock, err := Lock(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	read := waits(t, dir, false) // a reader waits for a change to end
	unlock()
	turn(t, read)
}

// Readers that come one after another in several lines leave no moment without one: a change
// still gets its turn, for new readers wait once it has asked.
func TestChangeIsNotStarved(t *testing.T) {
	old := LockWait
	LockWait = 3 * time.Second
	defer func() { LockWait = old }()
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, HistoryDir), 0o755)
	const held = 20 * time.Millisecond
	done := make(chan struct{})
	var readers sync.WaitGroup
	var reads atomic.Int64
	for range 6 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-done:
					return
				default:
				}
				unlock, err := Lock(dir, false)
				if err != nil {
					t.Error(err)
					return
				}
				time.Sleep(held)
				unlock()
				reads.Add(1)
			}
		}()
	}
	time.Sleep(5 * held)
	for i := range 5 {
		start := time.Now()
		unlock, err := Lock(dir, true)
		if err != nil {
			t.Errorf("change %d, after %d reads: %v", i, reads.Load(), err)
			break
		}
		t.Logf("change %d waited %v", i, time.Since(start))
		unlock()
	}
	before := reads.Load()
	time.Sleep(5 * held)
	if reads.Load() == before {
		t.Error("the readers never came back")
	}
	close(done)
	readers.Wait()
}

func TestLockGivesUp(t *testing.T) {
	old := LockWait
	LockWait = 50 * time.Millisecond
	defer func() { LockWait = old }()
	dir := t.TempDir()
	unlock, err := Lock(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if _, err := Lock(dir, true); err == nil || !strings.Contains(err.Error(), "another huesos has been using") {
		t.Fatalf("a busy project: %v", err)
	}
}

func TestReadingTakesNoFolder(t *testing.T) {
	dir := t.TempDir()
	unlock, err := Lock(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if _, err := os.Stat(filepath.Join(dir, HistoryDir)); err == nil {
		t.Fatal("reading a folder made its history folder")
	}
}

func TestVacantBesideALock(t *testing.T) {
	dir := t.TempDir()
	unlock, err := Lock(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if err := Vacant(dir); err != nil {
		t.Fatalf("a folder with only the lock: %v", err)
	}
	if _, err := Create(dir, [2]float64{100, 100}, [2]float64{50, 100}); err != nil {
		t.Fatal(err)
	}
	if err := Vacant(dir); err == nil {
		t.Fatal("a project's folder is not vacant")
	}
}

// Writers of one file each use a temporary file of their own: none fails, one of them wins.
func TestWritersOfOneFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "skeleton.json")
	var wg sync.WaitGroup
	errs := make(chan error, 8*20)
	for w := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 20 {
				errs <- WriteFile(path, fmt.Appendf(nil, "writer %d, write %d", w, i))
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil || !bytes.HasPrefix(data, []byte("writer ")) {
		t.Fatalf("%q, %v", data, err)
	}
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"skeleton.json"}) {
		t.Fatalf("left behind: %v", names)
	}
}
