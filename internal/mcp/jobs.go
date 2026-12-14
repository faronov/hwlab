package mcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/faronov/hwlab/internal/app"
	"github.com/faronov/hwlab/internal/apperr"
)

// Waiting for long calls: experiment_run, target_op and device_invoke wait
// at most `wait` for their result, so a client's request timeout is not hit.
const (
	defaultWait   = 45 * time.Second
	maxWait       = time.Hour
	progressEvery = 5 * time.Second
	// keptJobs bounds the finished jobs kept for job_status.
	keptJobs = 64
)

// parseWait reads a `wait` argument (default defaultWait, 0s..maxWait).
func parseWait(s string) (time.Duration, error) {
	if s == "" {
		return defaultWait, nil
	}
	d, err := app.ParseTime(s)
	if err != nil || d < 0 || time.Duration(d) > maxWait {
		return 0, apperr.Newf(apperr.InvalidArgument, "wait %q: want a duration from 0s to %v, e.g. 30s", s, maxWait)
	}
	return time.Duration(d), nil
}

// progress returns a ticker channel for progress notifications when the
// client sent a progress token (nil channel otherwise) and its stop function.
func progress(req *sdk.CallToolRequest) (<-chan time.Time, any, func()) {
	token := req.Params.GetProgressToken()
	if token == nil {
		return nil, nil, func() {}
	}
	tk := time.NewTicker(progressEvery)
	return tk.C, token, tk.Stop
}

// job is a target_op or device_invoke call whose wait expired: it goes on in
// the background and job_status collects its outcome.
type job struct {
	id, tool, what string
	started        time.Time
	cancel         context.CancelFunc
	done           chan struct{}

	// Set before done is closed.
	ended time.Time
	out   obj
	err   error
}

type jobs struct {
	mu sync.Mutex
	// prefix is random per server process, so a job id kept across a
	// reconnect is NOT_FOUND instead of naming another call.
	prefix string
	seq    int
	m      map[string]*job
	wg     sync.WaitGroup
	kept   []string // finished job ids, oldest first
}

// start runs fn with the job id, detached from the request context (its
// values are kept) so that an expired wait does not stop it; cancel stops it.
func (js *jobs) start(ctx context.Context, tool, what string, fn func(context.Context, string) (obj, error)) *job {
	jctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	js.mu.Lock()
	if js.prefix == "" {
		var b [4]byte
		_, _ = rand.Read(b[:])
		js.prefix = "job-" + hex.EncodeToString(b[:])
	}
	js.seq++
	j := &job{id: fmt.Sprintf("%s-%d", js.prefix, js.seq), tool: tool, what: what, started: time.Now(), cancel: cancel, done: make(chan struct{})}
	if js.m == nil {
		js.m = map[string]*job{}
	}
	js.m[j.id] = j
	js.mu.Unlock()
	js.wg.Add(1)
	go func() {
		defer js.wg.Done()
		defer cancel()
		out, err := fn(jctx, j.id)
		js.mu.Lock()
		j.out, j.err, j.ended = out, err, time.Now()
		js.kept = append(js.kept, j.id)
		for len(js.kept) > keptJobs {
			delete(js.m, js.kept[0])
			js.kept = js.kept[1:]
		}
		js.mu.Unlock()
		close(j.done)
	}()
	return j
}

// forget drops a job whose outcome was answered directly.
func (js *jobs) forget(j *job) {
	js.mu.Lock()
	defer js.mu.Unlock()
	delete(js.m, j.id)
	for i, id := range js.kept {
		if id == j.id {
			js.kept = append(js.kept[:i], js.kept[i+1:]...)
			break
		}
	}
}

// drain waits for the running jobs (a flash write is not cut off when the
// client goes away); when ctx ends first they are cancelled.
func (js *jobs) drain(ctx context.Context) {
	all := make(chan struct{})
	go func() { js.wg.Wait(); close(all) }()
	select {
	case <-all:
		return
	case <-ctx.Done():
	}
	js.mu.Lock()
	for _, j := range js.m {
		j.cancel()
	}
	js.mu.Unlock()
	<-all
}

// status describes a job; a finished one includes the answer its call would
// have given (result, or error/error_info and any partial result).
func (js *jobs) status(j *job, withOutcome bool) obj {
	js.mu.Lock()
	defer js.mu.Unlock()
	st := obj{"job_id": j.id, "tool": j.tool, "call": j.what, "state": "running", "elapsed_ns": time.Since(j.started)}
	if j.ended.IsZero() {
		return st
	}
	st["state"], st["elapsed_ns"] = "finished", j.ended.Sub(j.started)
	if !withOutcome {
		return st
	}
	for k, v := range j.out {
		st[k] = v
	}
	if j.err != nil {
		st["error"], st["error_info"] = j.err.Error(), app.Classify(j.err)
	}
	return st
}

func (js *jobs) get(id string) (*job, bool) {
	js.mu.Lock()
	defer js.mu.Unlock()
	j, ok := js.m[id]
	return j, ok
}

func (js *jobs) list() []obj {
	js.mu.Lock()
	all := make([]*job, 0, len(js.m))
	for _, j := range js.m {
		all = append(all, j)
	}
	js.mu.Unlock()
	sort.Slice(all, func(a, b int) bool { return all[a].started.Before(all[b].started) })
	out := make([]obj, 0, len(all))
	for _, j := range all {
		out = append(out, js.status(j, false))
	}
	return out
}

// callName names a call for job listings and progress messages.
func callName(plugin, device, call string) string {
	return strings.Trim(plugin+"/"+device, "/") + " " + call
}

// waitFor runs fn as a job and waits up to wait for it. Finished in time, the
// call answers as if it had run directly. Otherwise it answers state=running
// with the job id and the call goes on in the background (job_status). A
// request cancelled while waiting cancels the call, as before.
func (t *tools) waitFor(ctx context.Context, req *sdk.CallToolRequest, waitArg, tool, what string, fn func(context.Context, string) (obj, error)) (*sdk.CallToolResult, obj, error) {
	wait, err := parseWait(waitArg)
	if err != nil {
		return nil, nil, err
	}
	j := t.jobs.start(ctx, tool, what, fn)
	timer := time.NewTimer(wait)
	defer timer.Stop()
	tick, token, stop := progress(req)
	defer stop()
	for {
		select {
		case <-j.done:
			t.jobs.forget(j)
			return nil, j.out, j.err
		case <-timer.C:
			st := t.jobs.status(j, false)
			if st["state"] == "finished" {
				t.jobs.forget(j)
				return nil, j.out, j.err
			}
			st["next"] = "the call continues in the background: poll job_status {\"job\": \"" + j.id + "\"} until state is finished (its result or error is included)"
			return nil, st, nil
		case <-ctx.Done():
			j.cancel()
			<-j.done
			t.jobs.forget(j)
			return nil, nil, ctx.Err()
		case <-tick:
			_ = req.Session.NotifyProgress(ctx, &sdk.ProgressNotificationParams{ProgressToken: token, Progress: time.Since(j.started).Seconds(),
				Message: fmt.Sprintf("%s %s running: %.1f s", tool, what, time.Since(j.started).Seconds())})
		}
	}
}

type jobStatusIn struct {
	Job string `json:"job,omitempty" jsonschema:"job id returned by target_op or device_invoke; empty: all jobs, without results"`
}

func (t *tools) jobStatus(_ context.Context, _ *sdk.CallToolRequest, in jobStatusIn) (*sdk.CallToolResult, obj, error) {
	if in.Job == "" {
		return nil, obj{"jobs": t.jobs.list()}, nil
	}
	j, ok := t.jobs.get(in.Job)
	if !ok {
		return nil, nil, apperr.Newf(apperr.NotFound, "no job %q in this server process (finished jobs are kept for the last %d)", in.Job, keptJobs)
	}
	return nil, obj{"job": t.jobs.status(j, true)}, nil
}
