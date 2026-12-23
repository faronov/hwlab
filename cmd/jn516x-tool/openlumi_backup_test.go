package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// backupRig runs openlumi-backup.sh against stubs: a fake /proc in which
// pid 100 (a child of service instance 99, "zigbee2mqtt") holds the port, a
// stub init.d that frees the port on stop, a stub ubus and the tool as a
// shell stub whose behaviour per command comes from TOOL_<cmd> variables.
type backupRig struct {
	dir, kit, out, journal string
	env                    []string
}

func newBackupRig(t *testing.T, holderIsService bool) *backupRig {
	t.Helper()
	if _, err := exec.LookPath("sha256sum"); err != nil {
		t.Skip("no sha256sum")
	}
	r := &backupRig{dir: t.TempDir()}
	r.kit = filepath.Join(r.dir, "kit")
	r.out = filepath.Join(r.dir, "out", "bk")
	r.journal = filepath.Join(r.dir, "journal")
	proc, initd, bin := filepath.Join(r.dir, "proc"), filepath.Join(r.dir, "init.d"), filepath.Join(r.dir, "bin")
	port := filepath.Join(r.dir, "ttymxc1")
	for _, d := range []string{r.kit, filepath.Dir(r.out), initd, bin, filepath.Join(proc, "100", "fd"), filepath.Join(proc, "99")} {
		must(t, os.MkdirAll(d, 0o755))
	}
	must(t, os.WriteFile(port, nil, 0o600))
	must(t, os.Symlink(port, filepath.Join(proc, "100", "fd", "7")))
	must(t, os.WriteFile(filepath.Join(proc, "100", "stat"), []byte("100 (node main) S 99 1 1\n"), 0o600))
	must(t, os.WriteFile(filepath.Join(proc, "100", "comm"), []byte("node\n"), 0o600))
	must(t, os.WriteFile(filepath.Join(proc, "99", "stat"), []byte("99 (sh) S 1 1 1\n"), 0o600))
	pid := "99"
	if !holderIsService {
		pid = "55"
	}
	script := func(path, body string) { must(t, os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755)) }
	script(filepath.Join(initd, "zigbee2mqtt"), fmt.Sprintf(`echo "zigbee2mqtt $1" >>%q
[ "$1" = stop ] && rm -f %q
exit 0
`, r.journal, filepath.Join(proc, "100", "fd", "7")))
	script(filepath.Join(initd, "network"), "exit 0\n")
	script(filepath.Join(bin, "ubus"), fmt.Sprintf(`case "$4" in *zigbee2mqtt*) echo %s ;; esac
`, pid))
	script(filepath.Join(bin, "jsonfilter"), "cat\n")
	script(filepath.Join(r.kit, "jn516x-tool-readonly-linux-armv7"), fmt.Sprintf(`echo "tool $*" >>%q
trap 'echo "tool got TERM" >>%q; exit 1' TERM
eval "b=\${TOOL_$1:-0}"
case $b in
sleep) i=0; while [ $i -lt 100 ]; do sleep 0.1; i=$((i+1)); done; exit 0 ;;
esac
[ "$1" = backup ] && [ "$b" = 0 ] && mkdir "$2" && echo "abc  x.bin" >"$2/SHA256SUMS"
echo "$1 says $b"
exit $b
`, r.journal, r.journal))
	b, err := os.ReadFile(filepath.Join(r.kit, "jn516x-tool-readonly-linux-armv7"))
	must(t, err)
	sum := sha256.Sum256(b)
	must(t, os.WriteFile(filepath.Join(r.kit, "SHA256SUMS"), []byte(hex.EncodeToString(sum[:])+"  jn516x-tool-readonly-linux-armv7\n"), 0o600))
	s, err := os.ReadFile("openlumi-backup.sh")
	must(t, err)
	must(t, os.WriteFile(filepath.Join(r.kit, "openlumi-backup.sh"), s, 0o755))
	r.env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "JN_PORT="+port, "JN_PROC="+proc, "JN_INITD="+initd, "JN_UID=0")
	return r
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (r *backupRig) cmd(env ...string) *exec.Cmd {
	sh := os.Getenv("OPENLUMI_TEST_SH")
	if sh == "" {
		sh = "sh"
	}
	c := exec.Command(sh, filepath.Join(r.kit, "openlumi-backup.sh"), r.out)
	c.Env = append(append([]string{}, r.env...), env...)
	return c
}

func (r *backupRig) run(t *testing.T, env ...string) (int, string) {
	t.Helper()
	out, err := r.cmd(env...).CombinedOutput()
	code := 0
	var e *exec.ExitError
	if errors.As(err, &e) {
		code = e.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return code, string(out)
}

func (r *backupRig) journalText(t *testing.T) string {
	b, _ := os.ReadFile(r.journal)
	return string(b)
}

func (r *backupRig) report(t *testing.T) string {
	b, err := os.ReadFile(r.out + ".report.txt")
	must(t, err)
	return string(b)
}

func TestOpenLumiBackupStopsAndRestartsTheHolder(t *testing.T) {
	r := newBackupRig(t, true)
	code, out := r.run(t)
	j := r.journalText(t)
	want := "zigbee2mqtt stop\ntool info\ntool backup " + r.out + "\ntool check " + r.out + "\nzigbee2mqtt start\n"
	if code != 0 || j != want {
		t.Fatalf("exit %d\njournal:\n%s\noutput:\n%s", code, j, out)
	}
	rep := r.report(t)
	for _, s := range []string{"services to stop: zigbee2mqtt", "RESULT: backup complete", "abc  x.bin", "started again: zigbee2mqtt"} {
		if !strings.Contains(rep, s) {
			t.Fatalf("report lacks %q:\n%s", s, rep)
		}
	}
}

func TestOpenLumiBackupRestartsOnEveryExit(t *testing.T) {
	for _, c := range []struct {
		env  string
		code int
		res  string
	}{
		{"TOOL_info=3", 3, "read protected"},
		{"TOOL_info=5", 5, "may still be in its bootloader"},
		{"TOOL_backup=1", 1, "no backup"},
		{"TOOL_check=1", 1, "no backup"},
	} {
		r := newBackupRig(t, true)
		code, out := r.run(t, c.env)
		j := r.journalText(t)
		if code != c.code || !strings.HasPrefix(j, "zigbee2mqtt stop\n") || !strings.HasSuffix(j, "zigbee2mqtt start\n") || strings.Count(j, "zigbee2mqtt start") != 1 {
			t.Fatalf("%s: exit %d\njournal:\n%s\noutput:\n%s", c.env, code, j, out)
		}
		if !strings.Contains(r.report(t), c.res) {
			t.Fatalf("%s: report:\n%s", c.env, r.report(t))
		}
		if c.env == "TOOL_info=3" && strings.Contains(j, "tool backup") {
			t.Fatal("backup after a protected info")
		}
	}
}

func TestOpenLumiBackupInterruptedStopsTheToolAndRestarts(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		r := newBackupRig(t, true)
		c := r.cmd("TOOL_backup=sleep")
		must(t, c.Start())
		deadline := time.Now().Add(10 * time.Second)
		for !strings.Contains(r.journalText(t), "tool backup") {
			if time.Now().After(deadline) {
				t.Fatal("backup never started")
			}
			time.Sleep(20 * time.Millisecond)
		}
		must(t, c.Process.Signal(sig))
		err := c.Wait()
		j := r.journalText(t)
		if err == nil || !strings.Contains(j, "tool got TERM") || !strings.HasSuffix(j, "zigbee2mqtt start\n") || strings.Contains(j, "tool check") {
			t.Fatalf("%v: %v\njournal:\n%s", sig, err, j)
		}
		if !strings.Contains(r.report(t), "(interrupted)") {
			t.Fatalf("%v: report:\n%s", sig, r.report(t))
		}
	}
}

func TestOpenLumiBackupRefusesBeforeStoppingAnything(t *testing.T) {
	r := newBackupRig(t, false)
	if code, out := r.run(t); code != 10 || !strings.Contains(out, "55") && !strings.Contains(out, "node") || r.journalText(t) != "" {
		t.Fatalf("unknown holder: exit %d %s journal %q", code, out, r.journalText(t))
	}
	r = newBackupRig(t, true)
	f := filepath.Join(r.kit, "jn516x-tool-readonly-linux-armv7")
	b, _ := os.ReadFile(f)
	must(t, os.WriteFile(f, append(b, '#'), 0o755))
	if code, out := r.run(t); code != 10 || !strings.Contains(out, "does not match") || r.journalText(t) != "" {
		t.Fatalf("bad tool: exit %d %s journal %q", code, out, r.journalText(t))
	}
	r = newBackupRig(t, true)
	must(t, os.Mkdir(r.out, 0o700))
	if code, out := r.run(t); code != 10 || !strings.Contains(out, "exists") || r.journalText(t) != "" {
		t.Fatalf("existing destination: exit %d %s", code, out)
	}
	r = newBackupRig(t, true)
	if os.Geteuid() != 0 {
		if code, out := r.run(t, "JN_UID="); code != 10 || !strings.Contains(out, "root") || r.journalText(t) != "" {
			t.Fatalf("not root: exit %d %s", code, out)
		}
	}
}
