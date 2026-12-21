// SPDX-License-Identifier: MIT OR Apache-2.0

package par

import (
	"strings"
	"sync/atomic"
	"testing"
)

func TestDo(t *testing.T) {
	got := make([]int, 1000)
	Do(len(got), func(i int) { got[i] = i * i })
	for i, v := range got {
		if v != i*i {
			t.Fatalf("%d: %d", i, v)
		}
	}
	Do(0, func(int) { t.Fatal("called for nothing") })
}

func TestPanicReachesTheCaller(t *testing.T) {
	var done atomic.Int32
	defer func() {
		r, _ := recover().(string)
		if !strings.HasPrefix(r, "number 7") || !strings.Contains(r, "par_test.go") {
			t.Fatalf("recovered %q", r)
		}
		if done.Load() != 19 {
			t.Fatalf("%d of the others done", done.Load())
		}
	}()
	Do(20, func(i int) {
		if i == 7 {
			panic("number 7")
		}
		done.Add(1)
	})
	t.Fatal("no panic")
}
