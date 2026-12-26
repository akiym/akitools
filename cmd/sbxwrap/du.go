package sbxwrap

import (
	"cmp"
	"encoding/json/v2"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
)

// duCommand regroups `sbx df` by sandbox. sbx lists containers and volumes
// in separate tables; what one sandbox costs is the sum across both.
func duCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "du",
		Short: "Show host disk usage per sandbox (stopped ones included)",
		Long: `Show host disk usage per sandbox, stopped ones included.

The numbers are sbx df's (allocated bytes, not the fixed apparent sizes of
the sparse images), regrouped so each sandbox is one row:

  ROOTFS   the sandbox's writable root layer
  VOLUMES  its kit volumes (~/.claude/{projects,sessions,...} for claude)
  images   template and kit images, shared layers counted once

No sandbox is started, but the sbx daemon has to be running.`,
		Args: cobra.NoArgs,
		Run: func(_ *cobra.Command, _ []string) {
			out, err := sbx.Output("df", "--format", "json")
			if err != nil {
				die("du", 2, err)
			}
			var df diskUsage
			if err := json.Unmarshal(out, &df); err != nil {
				die("du", 2, fmt.Errorf("sbx df: %w", err))
			}
			list, err := sbx.List()
			if err != nil {
				die("du", 2, err)
			}
			rows, orphaned := duRows(df, list)
			fmt.Print(formatDuTable(rows, orphaned, df.imagesSize()))
		},
	}
}

// diskUsage is the part of `sbx df --format json` read here. The JSON
// carries every image, container and volume with or without --verbose.
type diskUsage struct {
	Containers []struct {
		Name  string `json:"name"`
		State string `json:"state"`
		Size  int64  `json:"size"`
	} `json:"containers"`
	Volumes []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	} `json:"volumes"`
	Summaries []struct {
		Type string `json:"type"`
		Size int64  `json:"size"`
	} `json:"summaries"`
}

// imagesSize takes sbx's own total: the per-image sizes each include the
// layers they share, so adding them up would count those repeatedly.
func (d diskUsage) imagesSize() int64 {
	for _, s := range d.Summaries {
		if s.Type == "Images" {
			return s.Size
		}
	}
	return 0
}

type duRow struct {
	name, status    string
	rootfs, volumes int64
}

// duRows returns one row per container, largest first, and the bytes of the
// volumes that belong to none of them. df does not say which sandbox a
// volume belongs to; its name does: sandbox-plugin-<sandbox>-<agent>-<hash>.
// Sandbox names contain hyphens themselves, so the agent from `sbx ls` is
// what makes the match exact.
func duRows(df diskUsage, list []sbx.Sandbox) ([]duRow, int64) {
	owners := make(map[string]string, len(list))
	for _, s := range list {
		owners[s.Name+"-"+s.Agent] = s.Name
	}
	volumes := map[string]int64{}
	var orphaned int64
	for _, v := range df.Volumes {
		key, ok := strings.CutPrefix(v.Name, "sandbox-plugin-")
		if i := strings.LastIndexByte(key, '-'); ok && i >= 0 {
			if owner, found := owners[key[:i]]; found {
				volumes[owner] += v.Size
				continue
			}
		}
		orphaned += v.Size
	}
	rows := make([]duRow, 0, len(df.Containers))
	for _, c := range df.Containers {
		rows = append(rows, duRow{name: c.Name, status: c.State, rootfs: c.Size, volumes: volumes[c.Name]})
		delete(volumes, c.Name)
	}
	for _, n := range volumes {
		orphaned += n
	}
	slices.SortFunc(rows, func(a, b duRow) int {
		return cmp.Or(cmp.Compare(b.rootfs+b.volumes, a.rootfs+a.volumes), cmp.Compare(a.name, b.name))
	})
	return rows, orphaned
}

// formatDuTable lays the rows out by hand rather than with tabwriter so the
// size columns can be right-aligned while the name and status stay left.
func formatDuTable(rows []duRow, orphaned, images int64) string {
	const sizeW = 8 // "1023.9G" is 7; one more so columns breathe
	nameW, statusW := len("NAME"), len("STATUS")
	for _, r := range rows {
		nameW = max(nameW, len(r.name))
		statusW = max(statusW, len(r.status))
	}
	var b strings.Builder
	line := func(name, status, rootfs, volumes, total string) {
		fmt.Fprintf(&b, "%-*s  %-*s  %*s  %*s  %*s\n", nameW, name, statusW, status, sizeW-1, rootfs, sizeW-1, volumes, sizeW, total)
	}
	line("NAME", "STATUS", "ROOTFS", "VOLUMES", "TOTAL")
	total := orphaned + images
	for _, r := range rows {
		line(r.name, r.status, humanSize(r.rootfs), humanSize(r.volumes), humanSize(r.rootfs+r.volumes))
		total += r.rootfs + r.volumes
	}
	// The summary rows span the first four columns.
	spanW := nameW + 2 + statusW + 2 + (sizeW - 1) + 2 + (sizeW - 1)
	summary := func(label string, n int64) {
		fmt.Fprintf(&b, "%-*s  %*s\n", spanW, label, sizeW, humanSize(n))
	}
	if orphaned > 0 {
		summary("volumes of no listed sandbox", orphaned)
	}
	summary("images (templates, kits)", images)
	summary("total", total)
	return b.String()
}

// humanSize formats like `du -h`: base 1024, one decimal from K upward.
func humanSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%dB", n)
	}
	units := []string{"K", "M", "G", "T"}
	v := float64(n) / 1024
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	return fmt.Sprintf("%.1f%s", v, units[i])
}
