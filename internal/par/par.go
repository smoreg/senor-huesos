// SPDX-License-Identifier: MIT OR Apache-2.0

// Package par runs independent pieces of work on all cores.
package par

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"sync"
)

// Do calls f(0) to f(n-1), as many at once as there are cores, and returns when all are done. If
// one panics, Do panics with the same words once the rest are done, so the caller can recover.
func Do(n int, f func(i int)) {
	free := make(chan struct{}, runtime.GOMAXPROCS(0))
	var wg sync.WaitGroup
	var once sync.Once
	crash := ""
	for i := range n {
		free <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					once.Do(func() { crash = fmt.Sprintf("%v\n\n%s", r, debug.Stack()) })
				}
				<-free
			}()
			f(i)
		}()
	}
	wg.Wait()
	if crash != "" {
		panic(crash)
	}
}
