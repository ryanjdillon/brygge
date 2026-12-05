package mail

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestUserLocks(t *testing.T) {
	var l userLocks
	ctx := context.Background()

	unlockA, err := l.lock(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}

	// Another user does not wait for "a".
	short, cancel := context.WithTimeout(ctx, time.Second)
	unlockB, err := l.lock(short, "b")
	cancel()
	if err != nil {
		t.Fatalf("a different user waited: %v", err)
	}
	unlockB()

	// A waiter for "a" leaves as soon as its context ends.
	short, cancel = context.WithTimeout(ctx, 50*time.Millisecond)
	start := time.Now()
	_, err = l.lock(short, "a")
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want DeadlineExceeded", err)
	}
	if waited := time.Since(start); waited > time.Second {
		t.Fatalf("a cancelled waiter returned after %s", waited)
	}

	// A waiter gets the lock when the holder lets go.
	got := make(chan func(), 1)
	go func() {
		unlock, err := l.lock(ctx, "a")
		if err != nil {
			t.Errorf("waiter: %v", err)
			close(got)
			return
		}
		got <- unlock
	}()
	select {
	case <-got:
		t.Fatal("the waiter got a held lock")
	case <-time.After(50 * time.Millisecond):
	}
	unlockA()
	select {
	case unlock := <-got:
		if unlock != nil {
			unlock()
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the waiter never got the released lock")
	}

	l.mu.Lock()
	n := len(l.held)
	l.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d keys left in the map after every unlock", n)
	}
}
