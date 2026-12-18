package agent

import (
	"context"
	"testing"
	"time"

	"github.com/docker/docker/api/types/events"
)

func TestEventWatcherChannelsNoRace(t *testing.T) {
	w := &EventWatcher{
		oomSeen:  make(map[string]struct{}),
		eventsCh: make(chan ContainerEvent, 8),
		exitsCh:  make(chan *CapturedExit, 8),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go func() {
		w.eventsCh <- ContainerEvent{ContainerID: "c1", Action: events.ActionDie, Timestamp: time.Now().UTC()}
		w.exitsCh <- &CapturedExit{ContainerID: "c1", ContainerName: "api", ExitCode: 137, OOMKilled: true}
	}()

	select {
	case ev := <-w.Events():
		if ev.ContainerID != "c1" || ev.Action != events.ActionDie {
			t.Fatalf("unexpected event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for event")
	}

	select {
	case cap := <-w.Exits():
		if cap.ContainerID != "c1" || cap.ExitCode != 137 || !cap.OOMKilled {
			t.Fatalf("unexpected captured exit: %+v", cap)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for captured exit")
	}

	_ = ctx
}
