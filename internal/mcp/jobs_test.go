package mcp

import (
	"context"
	"regexp"
	"testing"
	"time"
)

// drain waits for jobs still running when the server stops, and cancels them
// only when its context ends.
func TestJobsDrain(t *testing.T) {
	var js jobs
	j := js.start(context.Background(), "target_op", "x", func(context.Context, string) (obj, error) {
		time.Sleep(100 * time.Millisecond)
		return obj{"result": 1}, nil
	})
	js.drain(context.Background())
	if st := js.status(j, true); st["state"] != "finished" || st["result"] != 1 {
		t.Fatalf("drain returned before the job finished: %v", st)
	}
	ctx, cancel := context.WithCancel(context.Background())
	j = js.start(context.Background(), "target_op", "y", func(ctx context.Context, _ string) (obj, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	cancel()
	js.drain(ctx)
	if st := js.status(j, true); st["state"] != "finished" || st["error"] == nil {
		t.Fatalf("an ended context did not cancel the job: %v", st)
	}
}

func TestFinishedJobsAreBounded(t *testing.T) {
	var js jobs
	var first string
	for range keptJobs + 5 {
		j := js.start(context.Background(), "device_invoke", "z", func(context.Context, string) (obj, error) { return nil, nil })
		if first == "" {
			first = j.id
		}
		<-j.done
	}
	if n := len(js.list()); n != keptJobs {
		t.Fatalf("%d jobs kept", n)
	}
	if _, ok := js.get(first); ok {
		t.Fatal("the oldest finished job was kept")
	}
}

// Job ids carry a random per-process prefix: an id from an earlier server
// process never names a call of this one.
func TestJobIDsDifferPerProcess(t *testing.T) {
	var a, b jobs
	noop := func(context.Context, string) (obj, error) { return nil, nil }
	ja, jb := a.start(context.Background(), "t", "x", noop), b.start(context.Background(), "t", "x", noop)
	<-ja.done
	<-jb.done
	if !regexp.MustCompile(`^job-[0-9a-f]{8}-1$`).MatchString(ja.id) || ja.id == jb.id {
		t.Fatalf("ids %q %q", ja.id, jb.id)
	}
	if _, ok := b.get(ja.id); ok {
		t.Fatal("another process's id resolved")
	}
}
