package lock

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWaitContextStopsWhenTheLockStaysHeld(t *testing.T) {
	path := t.TempDir() + "/held.lock"
	held, err := Take(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Release() }()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := WaitContext(ctx, path)
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("WaitContext error = %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("WaitContext did not stop")
	}
}
