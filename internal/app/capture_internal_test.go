package app

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/faronov/hwlab/internal/experiment"
	pluginv1 "github.com/faronov/hwlab/pkg/api/pluginv1"
)

func twoDevices(a, b string) *experiment.Experiment {
	return &experiment.Experiment{Name: "x", Duration: experiment.Duration(1), Devices: []experiment.DeviceSpec{
		{Alias: "power", Plugin: "stub", Device: a}, {Alias: "other", Plugin: "stub", Device: b}}}
}

func streaming(ids ...string) (out []*pluginv1.Device) {
	for _, id := range ids {
		out = append(out, stubDevice(id, pluginv1.CapTimedCapture))
	}
	return out
}

// Two runs may use the same alias. Undoing the failed one must not stop, and
// so switch off, the capture of the other.
func TestFailedRunDoesNotStopAnotherOne(t *testing.T) {
	a := internalApp(t)
	var (
		mu      sync.Mutex
		running = map[string]string{} // capture id -> device
		stopped []string
	)
	s := addStub(t, a, &stub{devs: streaming("a", "b", "c", "d"), stream: func(ctx context.Context) { <-ctx.Done() },
		start: func(_ context.Context, req *pluginv1.StartCaptureRequest) error {
			mu.Lock()
			defer mu.Unlock()
			if _, dup := running[req.GetCaptureId()]; dup {
				return status.Error(codes.AlreadyExists, "capture id already in use")
			}
			if req.GetDeviceId() == "d" {
				return errors.New("no trigger")
			}
			running[req.GetCaptureId()] = req.GetDeviceId()
			return nil
		},
		stop: func(id string, _ bool) (*pluginv1.StopCaptureResponse, error) {
			mu.Lock()
			defer mu.Unlock()
			stopped = append(stopped, running[id])
			return &pluginv1.StopCaptureResponse{}, nil
		}})
	_ = s
	first := twoDevices("a", "b")
	first.Duration = experiment.Duration(1e12)
	if _, err := a.StartCapture(context.Background(), ExperimentSpec(first, false)); err != nil {
		t.Fatal(err)
	}
	if _, err := a.RunExperiment(context.Background(), twoDevices("c", "d"), false); err == nil || !strings.Contains(err.Error(), "no trigger") {
		t.Fatalf("second run: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, d := range stopped {
		if d == "a" || d == "b" {
			t.Errorf("the failed run stopped %q of the other run", d)
		}
	}
}

// The first error of a failed start does not hide that another device could
// not be cleaned up.
func TestFailedStartReportsEveryDevice(t *testing.T) {
	for name, c := range map[string]struct {
		res  *pluginv1.StopCaptureResponse
		err  error
		want string
	}{
		"supply left on":  {res: &pluginv1.StopCaptureResponse{Error: "MAY STILL BE ON"}, want: "power: MAY STILL BE ON"},
		"no confirmation": {err: status.Error(codes.DeadlineExceeded, "no answer"), want: "powered is unknown"},
		"never started":   {err: status.Error(codes.NotFound, "no such capture")},
	} {
		t.Run(name, func(t *testing.T) {
			a := internalApp(t)
			entered := make(chan struct{})
			addStub(t, a, &stub{devs: streaming("a", "b"),
				start: func(ctx context.Context, req *pluginv1.StartCaptureRequest) error {
					if req.GetDeviceId() == "a" {
						close(entered)
						<-ctx.Done()
						return ctx.Err()
					}
					<-entered
					return errors.New("no trigger")
				},
				stop: func(id string, abandon bool) (*pluginv1.StopCaptureResponse, error) {
					if !abandon {
						t.Error("the plugin is not told that the run was abandoned")
					}
					if strings.HasSuffix(id, "/other") {
						return &pluginv1.StopCaptureResponse{Error: "no trigger"}, nil
					}
					return c.res, c.err
				}})
			_, err := a.RunExperiment(context.Background(), twoDevices("a", "b"), false)
			if err == nil || !strings.HasPrefix(err.Error(), "start capture other: no trigger") || !strings.Contains(err.Error(), c.want) || strings.Count(err.Error(), "no trigger") != 1 {
				t.Errorf("error: %v", err)
			}
			if c.want == "" && strings.Contains(err.Error(), "power") {
				t.Errorf("noise: %v", err)
			}
		})
	}
}

// An error in the stop answer fails the run and keeps its data.
func TestStopErrorFailsTheRun(t *testing.T) {
	a := internalApp(t)
	addStub(t, a, &stub{devs: streaming("a", "b"), stop: func(string, bool) (*pluginv1.StopCaptureResponse, error) {
		return &pluginv1.StopCaptureResponse{Error: "unplugged", Stats: &pluginv1.CaptureStats{Samples: 5}}, nil
	}})
	res, err := a.RunExperiment(context.Background(), twoDevices("a", "b"), false)
	if err == nil || !strings.Contains(err.Error(), "unplugged") || res == nil || res.Status != "failed" || res.Samples != 10 {
		t.Errorf("%+v %v", res, err)
	}
}
