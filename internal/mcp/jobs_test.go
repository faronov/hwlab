package mcp

import (
	"context"
	"testing"
	"time"
)

// drain waits for jobs still running when the server stops, and cancels them
// only when its context ends.
func TestJobsDrain(t *testing.T) {
	var js jobs
	j := js.start(context.Background(), "target_op", "x", func(context.Context) (obj, error) {
		time.Sleep(100 * time.Millisecond)
		return obj{"result": 1}, nil
	})
	js.drain(context.Background())
	if st := js.status(j, true); st["state"] != "finished" || st["result"] != 1 {
		t.Fatalf("drain returned before the job finished: %v", st)
	}
	ctx, cancel := context.WithCancel(context.Background())
	j = js.start(context.Background(), "target_op", "y", func(ctx context.Context) (obj, error) {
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
	for range keptJobs + 5 {
		<-js.start(context.Background(), "device_invoke", "z", func(context.Context) (obj, error) { return nil, nil }).done
	}
	if n := len(js.list()); n != keptJobs {
		t.Fatalf("%d jobs kept", n)
	}
	if _, ok := js.get("job-1"); ok {
		t.Fatal("the oldest finished job was kept")
	}
}
