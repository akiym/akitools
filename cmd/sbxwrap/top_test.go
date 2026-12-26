package sbxwrap

import (
	"strings"
	"testing"
)

// topSample is `top -bcn2 -d1 -w512` from a sandbox on procps 4.0.4, cut
// down: the first iteration carries since-start figures that must be ignored.
const topSample = `top - 20:03:26 up  6:45,  0 users,  load average: 0.12, 0.03, 0.01
Tasks:   8 total,   1 running,   7 sleeping,   0 stopped,   0 zombie
%Cpu(s):  0.0 us,  0.0 sy,  0.0 ni,100.0 id,  0.0 wa,  0.0 hi,  0.0 si,  0.0 st 
MiB Mem :  32481.3 total,  28982.5 free,    717.5 used,   3095.0 buff/cache     
MiB Swap:      0.0 total,      0.0 free,      0.0 used.  31763.8 avail Mem 

    PID USER      PR  NI    VIRT    RES    SHR S  %CPU  %MEM     TIME+ COMMAND
    141 agent     20   0   37.9g 300016 215744 S  90.0   0.9   0:28.61 claude --dangerously-skip-permissions
      2 agent     20   0   15424   6832   5168 S  50.0   0.0   0:00.00 sleep infinity

top - 20:03:27 up  6:45,  0 users,  load average: 0.12, 0.03, 0.01
Tasks:   8 total,   1 running,   7 sleeping,   0 stopped,   0 zombie
%Cpu(s):  0.1 us,  0.2 sy,  0.0 ni, 99.4 id,  0.0 wa,  0.0 hi,  0.3 si,  0.0 st 
MiB Mem :  32481.3 total,  28982.5 free,    717.5 used,   3095.0 buff/cache     
MiB Swap:      0.0 total,      0.0 free,      0.0 used.  31763.8 avail Mem 

    PID USER      PR  NI    VIRT    RES    SHR S  %CPU  %MEM     TIME+ COMMAND
    141 agent     20   0   37.9g   1.2g 215744 S   2.0   0.9   0:28.61 claude --dangerously-skip-permissions --model x
  26001 agent     20   0    9232   5440   3312 R   1.0   0.0   0:00.01 top -bcn2 -d1 -w512
      2 agent     20   0   15424   6832   5168 S   0.0   0.0   0:00.00 sleep infinity
`

func TestParseTopReadsTheLastIteration(t *testing.T) {
	procs := parseTop("claude-a", topSample)
	if len(procs) != 2 {
		t.Fatalf("got %d processes, want 2 (the measuring top left out): %+v", len(procs), procs)
	}
	p := procs[0]
	if p.pid != "141" || p.cpu != 2.0 || p.command != "claude --dangerously-skip-permissions --model x" {
		t.Errorf("first process = %+v", p)
	}
	if want := topSize("1.2g"); want < 1<<30 || p.res != want {
		t.Errorf("res = %d, want %d (1.2g)", p.res, want)
	}
	if procs[1].res != 6832<<10 {
		t.Errorf("res = %d, want 6832 KiB", procs[1].res)
	}
}

func TestFormatTop(t *testing.T) {
	procs := []topProc{
		{sandbox: "claude-a", pid: "141", cpu: 2.0, res: 300 << 20, command: "claude"},
		{sandbox: "claude-a", pid: "2", cpu: 0, res: 1 << 20, command: "sleep infinity"},
		{sandbox: "claude-busy", pid: "77", cpu: 180.5, res: 2 << 30, command: "node " + strings.Repeat("x", 200)},
		{sandbox: "claude-busy", pid: "78", cpu: 20, res: 1 << 20, command: "esbuild"},
	}
	got := formatTop([]string{"claude-a", "claude-busy", "claude-idle"}, procs, 2, false)
	want := `SANDBOX        %CPU
claude-busy   200.5
claude-a        2.0
claude-idle     0.0

SANDBOX          PID    %CPU      RES  COMMAND
claude-busy       77   180.5     2.0G  node ` + strings.Repeat("x", 94) + `…
claude-busy       78    20.0     1.0M  esbuild
`
	if got != want {
		t.Errorf("formatTop:\n%s\nwant:\n%s", got, want)
	}

	if all := formatTop([]string{"claude-a", "claude-busy"}, procs, 0, true); !strings.Contains(all, strings.Repeat("x", 200)) || strings.Contains(all, "sleep infinity") {
		t.Errorf("with no limit and --no-trunc: want the whole command and no idle process:\n%s", all)
	}
}
