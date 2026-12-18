package main

import (
	"context"
	"sync"
)

// slot is one runner of a `tester run` process. A runner works on one run at
// a time, so a process that should work on several runs at once starts
// several runners.
type slot interface {
	Run()
	Stop(ctx context.Context)
}

// runAll runs every slot in its own goroutine and returns once all of them
// have returned from Run, which they do after Stop.
func runAll(slots []slot) {
	var wg sync.WaitGroup
	for _, s := range slots {
		wg.Add(1)
		go func(s slot) {
			defer wg.Done()
			s.Run()
		}(s)
	}
	wg.Wait()
}

// stopAll stops every slot at the same time, so the time given by ctx to let
// runs in flight finish is shared and not spent once per slot, and returns
// when they have all stopped.
func stopAll(ctx context.Context, slots []slot) {
	var wg sync.WaitGroup
	for _, s := range slots {
		wg.Add(1)
		go func(s slot) {
			defer wg.Done()
			s.Stop(ctx)
		}(s)
	}
	wg.Wait()
}
