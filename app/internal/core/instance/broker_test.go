package instance

import (
	"testing"
	"time"
)

func TestQueuedLaunchesKeepArrivalOrder(t *testing.T) {
	b := &Broker{}
	if !b.accept(Launch{Args: []string{"first"}}) {
		t.Fatal("queue rejected launch")
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	out := make(chan string, 2)
	b.SetHandler(func(l Launch) {
		if l.Args[0] == "first" {
			close(entered)
			<-release
		}
		out <- l.Args[0]
	})
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("dispatcher did not start")
	}
	if !b.accept(Launch{Args: []string{"second"}}) {
		t.Fatal("queue rejected second launch")
	}
	close(release)
	for _, want := range []string{"first", "second"} {
		select {
		case got := <-out:
			if got != want {
				t.Fatalf("got %s want %s", got, want)
			}
		case <-time.After(time.Second):
			t.Fatal("dispatch did not finish")
		}
	}
	b.Close()
}
