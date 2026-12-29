//go:build darwin || linux

package ggcef

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// cpuSeconds is what the helper and its children have used so far.
func cpuSeconds(t *testing.T, pid int) (total float64) {
	out, err := exec.Command("ps", "-axo", "pid=,ppid=,time=").Output()
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(string(out)) {
		f := strings.Fields(line)
		if len(f) != 3 || (f[0] != strconv.Itoa(pid) && f[1] != strconv.Itoa(pid)) {
			continue
		}
		s := 0.0
		for part := range strings.SplitSeq(f[2], ":") {
			n, _ := strconv.ParseFloat(part, 64)
			s = s*60 + n
		}
		total += s
	}
	return total
}

func ownCPU() float64 {
	var u syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &u)
	return time.Duration(u.Utime.Nano() + u.Stime.Nano()).Seconds()
}

// TestFrameRate reports what a page that changes all over costs at the size of
// a large window. Set GGCEF_BENCH to run it, alone.
func TestFrameRate(t *testing.T) {
	if os.Getenv("GGCEF_BENCH") == "" {
		t.Skip("GGCEF_BENCH is not set")
	}
	ctx, p := startHelper(t, Options{})
	url := serve(t, `<body style="margin:0;height:100vh"><script>
let n = 0; (function f() { document.body.style.background = "hsl(" + (n++ % 360) + ",80%,50%)"; requestAnimationFrame(f) })();
</script>`)
	var frames atomic.Int64
	if _, err := p.Default.NewView(ctx, ViewOptions{URL: url, Width: 1600, Height: 1000, Scale: 2, Handler: Handler{
		Frame: func(f *Frame) { frames.Add(1); f.Release() },
	}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)
	n, own, helper, start := frames.Load(), ownCPU(), cpuSeconds(t, p.cmd.Process.Pid), time.Now()
	time.Sleep(6 * time.Second)
	s := time.Since(start).Seconds()
	t.Logf("3200x2000: %.1f frames/s, host %.0f%% CPU, helper %.0f%% CPU", float64(frames.Load()-n)/s,
		100*(ownCPU()-own)/s, 100*(cpuSeconds(t, p.cmd.Process.Pid)-helper)/s)
}
