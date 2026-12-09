package cli

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"testing"
	"time"
)

func TestAWaitingPromptEndsWhenTheRunIsInterrupted(t *testing.T) {
	t.Parallel()
	stdin, keyboard, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close() }()
	defer func() { _ = keyboard.Close() }()
	prompt := terminalPrompter{reader: bufio.NewReader(stdin), out: io.Discard}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	answered := make(chan error, 1)
	go func() {
		_, err := prompt.Confirm(ctx, "Replace it? [y/N] ")
		answered <- err
	}()
	select {
	case err := <-answered:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("the prompt ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the prompt kept waiting after the interrupt")
	}
}
