package sbxwrap

import (
	"cmp"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
)

// topCommand answers what the host cannot: there every sandbox's load shows
// up as one VM process, with nothing saying which sandbox or what in it.
func topCommand() *cobra.Command {
	var lines int
	var noTrunc bool
	cmd := &cobra.Command{
		Use:   "top",
		Short: "Show what is using CPU inside the running sandboxes",
		Long: `Show what is using CPU inside the running sandboxes: each sandbox's total,
then the busiest processes across all of them.

%CPU is measured over one second and counts one core as 100, as top does.
Only running sandboxes are asked, so nothing is started. Load that no
process in a sandbox accounts for (the VM's file sharing, the proxy) does
not show up here.`,
		Args: cobra.NoArgs,
		Run: func(_ *cobra.Command, _ []string) {
			list, err := sbx.List()
			if err != nil {
				die("top", 2, err)
			}
			var running []string
			for _, s := range list {
				if isRunning(s) {
					running = append(running, s.Name)
				}
			}
			if len(running) == 0 {
				fmt.Println("no running sandboxes")
				return
			}
			procs := make([][]topProc, len(running))
			var wg sync.WaitGroup
			for i, name := range running {
				wg.Go(func() {
					// -c for the whole command line, -w so it is not cut at 80 columns.
					out, err := sbx.Output("exec", name, "--", "top", "-bcn2", "-d1", "-w512")
					if err != nil {
						fmt.Fprintf(os.Stderr, "sbxwrap top: %v\n", err)
						return
					}
					procs[i] = parseTop(name, string(out))
				})
			}
			wg.Wait()
			fmt.Print(formatTop(running, slices.Concat(procs...), lines, noTrunc))
		},
	}
	cmd.Flags().IntVarP(&lines, "lines", "n", 20, "how many processes to list (0 for all that used any CPU)")
	cmd.Flags().BoolVar(&noTrunc, "no-trunc", false, "do not shorten long command lines")
	return cmd
}

type topProc struct {
	sandbox string
	pid     string
	cpu     float64
	res     int64
	command string
}

// parseTop reads the last iteration of `top -b`. The first one reports CPU
// since each process started, which says nothing about now; only a later
// one covers the delay just waited.
func parseTop(sandbox, out string) []topProc {
	if i := strings.LastIndex(out, "\ntop - "); i >= 0 {
		out = out[i+1:]
	}
	var procs []topProc
	inTable := false
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if !inTable {
			inTable = len(f) > 0 && f[0] == "PID"
			continue
		}
		// PID USER PR NI VIRT RES SHR S %CPU %MEM TIME+ COMMAND...
		if len(f) < 12 {
			continue
		}
		cpu, err := strconv.ParseFloat(f[8], 64)
		if err != nil {
			continue
		}
		command := strings.Join(f[11:], " ")
		if strings.HasPrefix(command, "top -bcn2 ") {
			continue
		}
		procs = append(procs, topProc{sandbox: sandbox, pid: f[0], cpu: cpu, res: topSize(f[5]), command: command})
	}
	return procs
}

// topSize reads a memory column of top: KiB, or a scaled figure with a unit
// suffix once the number outgrows the column ("37.9g").
func topSize(s string) int64 {
	scale := int64(1024)
	if n := len(s); n > 0 {
		if i := strings.IndexByte("mgtp", s[n-1]); i >= 0 {
			s = s[:n-1]
			for range i + 1 {
				scale *= 1024
			}
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return int64(v * float64(scale))
}

const topCommandWidth = 100

func formatTop(sandboxes []string, procs []topProc, lines int, noTrunc bool) string {
	totals := make(map[string]float64, len(sandboxes))
	nameW := len("SANDBOX")
	for _, s := range sandboxes {
		totals[s] = 0
		nameW = max(nameW, len(s))
	}
	var busy []topProc
	for _, p := range procs {
		totals[p.sandbox] += p.cpu
		if p.cpu > 0 {
			busy = append(busy, p)
		}
	}
	sandboxes = slices.Clone(sandboxes)
	slices.SortFunc(sandboxes, func(a, b string) int {
		return cmp.Or(cmp.Compare(totals[b], totals[a]), cmp.Compare(a, b))
	})
	slices.SortStableFunc(busy, func(a, b topProc) int { return cmp.Compare(b.cpu, a.cpu) })
	if lines > 0 && len(busy) > lines {
		busy = busy[:lines]
	}

	var b strings.Builder
	fmt.Fprintf(&b, "%-*s  %6s\n", nameW, "SANDBOX", "%CPU")
	for _, s := range sandboxes {
		fmt.Fprintf(&b, "%-*s  %6.1f\n", nameW, s, totals[s])
	}
	if len(busy) == 0 {
		return b.String()
	}
	fmt.Fprintf(&b, "\n%-*s  %7s  %6s  %7s  %s\n", nameW, "SANDBOX", "PID", "%CPU", "RES", "COMMAND")
	for _, p := range busy {
		command := p.command
		if r := []rune(command); !noTrunc && len(r) > topCommandWidth {
			command = string(r[:topCommandWidth-1]) + "…"
		}
		fmt.Fprintf(&b, "%-*s  %7s  %6.1f  %7s  %s\n", nameW, p.sandbox, p.pid, p.cpu, humanSize(p.res), command)
	}
	return b.String()
}
