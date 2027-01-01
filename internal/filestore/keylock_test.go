package filestore

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestKeyLocksSerializeTheSameKey(t *testing.T) {
	var locks KeyLocks
	unlock, err := locks.Lock(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	done := make(chan struct{})
	go func() {
		close(started)
		unlock2, err := locks.Lock(t.Context(), "a")
		if err != nil {
			t.Error(err)
			close(done)
			return
		}
		unlock2()
		close(done)
	}()
	<-started
	select {
	case <-done:
		t.Fatal("second lock on the same key did not wait")
	case <-time.After(20 * time.Millisecond):
	}
	unlock()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("second lock never acquired")
	}
}

func TestKeyLocksAllowDifferentKeysAtOnce(t *testing.T) {
	var locks KeyLocks
	unlockA, err := locks.Lock(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	defer unlockA()

	done := make(chan struct{})
	go func() {
		unlockB, err := locks.Lock(t.Context(), "b")
		if err != nil {
			t.Error(err)
			close(done)
			return
		}
		unlockB()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("lock on a different key waited")
	}
}

func TestKeyLocksRespectACancelledContext(t *testing.T) {
	var locks KeyLocks
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := locks.Lock(ctx, "a"); err != context.Canceled {
		t.Fatalf("Lock = %v, want context.Canceled", err)
	}

	unlock, err := locks.Lock(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	waitCtx, waitCancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Add(1)
	var got atomic.Value
	go func() {
		defer wg.Done()
		_, err := locks.Lock(waitCtx, "a")
		got.Store(err)
	}()
	time.Sleep(10 * time.Millisecond)
	waitCancel()
	wg.Wait()
	if err, _ := got.Load().(error); err != context.Canceled {
		t.Fatalf("waiting Lock = %v, want context.Canceled", err)
	}
}
