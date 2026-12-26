package sbxwrap

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/backup"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/xdg"
)

func backupCommand() *cobra.Command {
	var keep, all bool
	cmd := &cobra.Command{
		Use:   "backup [sandbox...]",
		Short: "Back up agent logs from stopped sandboxes, then remove them",
		Long: `Back up the agent logs (claude, codex, opencode) of stopped sandboxes, then
offer to remove those sandboxes.

Without arguments every stopped sandbox is backed up, not only the current
directory's. The logs are read straight from the sandboxes' disk images on
the host, so no sandbox is started.

Logs kept in a sandbox's root layer cannot be told apart by sandbox and are
always backed up for all of them: codex's, opencode's, and claude's unless
the sandbox predates sbx 0.51 and holds them in a volume of its own.`,
		Run: func(_ *cobra.Command, args []string) {
			list, err := sbx.List()
			if err != nil {
				die("backup", 2, err)
			}
			targets, err := backupTargets(list, args, all)
			if err != nil {
				die("backup", 2, err)
			}
			if len(targets) == 0 {
				fmt.Println("no stopped sandboxes")
				return
			}
			croot, err := backup.ContainerdRoot()
			if err != nil {
				die("backup", 2, err)
			}
			// Kept where the standalone sbx-backup command wrote, so earlier
			// backups and new ones stay in one tree.
			root, err := xdg.DataDir("akitools", "sbx-backup")
			if err != nil {
				die("backup", 2, err)
			}

			for _, s := range targets {
				if isRunning(s) {
					fmt.Printf("note: %s is running; logs kept in its root layer may be stale\n", s.Name)
				}
			}

			// A snapshot failure is reported only after the Claude volumes are
			// saved: an unrelated unreadable snapshot must not cost the logs
			// that could still be rescued, and failing afterwards still blocks
			// removal.
			total, snapErr := backup.Snapshots(croot, root)
			for _, s := range targets {
				n, err := backup.Claude(s.Name, croot, root)
				total += n
				if err != nil {
					die("backup", 1, fmt.Errorf("%s: %w", s.Name, err))
				}
			}
			fmt.Printf("saved %d files to %s\n", total, displayPath(root))
			check("backup", snapErr)
			if keep {
				return
			}

			// Running sandboxes are only ever backed up (--all), never removed.
			var stopped []string
			for _, s := range targets {
				if !isRunning(s) {
					stopped = append(stopped, s.Name)
				}
			}
			check("backup", removeSandboxes(stopped))
		},
	}
	cmd.Flags().BoolVar(&keep, "keep", false, "back up only; do not remove sandboxes")
	cmd.Flags().BoolVarP(&all, "all", "a", false, "include running sandboxes in the backup (only stopped ones are removed)")
	return cmd
}

// backupTargets picks the sandboxes to back up: the named ones, or every
// stopped one. A running sandbox is refused unless all is set, because its
// root layer reaches the disk image only when it stops.
func backupTargets(list []sbx.Sandbox, names []string, all bool) ([]sbx.Sandbox, error) {
	if len(names) == 0 {
		var targets []sbx.Sandbox
		for _, s := range list {
			if all || !isRunning(s) {
				targets = append(targets, s)
			}
		}
		return targets, nil
	}
	byName := make(map[string]sbx.Sandbox, len(list))
	for _, s := range list {
		byName[s.Name] = s
	}
	targets := make([]sbx.Sandbox, 0, len(names))
	for _, name := range names {
		s, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("sandbox not found: %s", name)
		}
		if isRunning(s) && !all {
			return nil, fmt.Errorf("sandbox %s is running; stop it first or use --all", name)
		}
		targets = append(targets, s)
	}
	return targets, nil
}

func isRunning(s sbx.Sandbox) bool {
	return s.Status == "running"
}

func displayPath(p string) string {
	home, err := os.UserHomeDir()
	if err == nil && strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return p
}

// removeSandboxes confirms and removes the named sandboxes in one batch.
func removeSandboxes(names []string) error {
	if len(names) == 0 {
		return nil
	}
	if !confirmRemoval(names) {
		fmt.Printf("kept %s\n", strings.Join(names, ", "))
		return nil
	}
	for _, name := range names {
		if err := sbx.Run("rm", "--force", name); err != nil {
			return err
		}
		fmt.Printf("removed %s\n", name)
	}
	return nil
}

func confirmRemoval(names []string) bool {
	if !isatty.IsTerminal(os.Stdin.Fd()) {
		fmt.Println("stdin is not a terminal; skipping removal")
		return false
	}
	fmt.Println("The following stopped sandboxes will be removed:")
	for _, name := range names {
		fmt.Printf("  %s\n", name)
	}
	fmt.Print("Do you want to continue? [y/N]: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return false
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}
