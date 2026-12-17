package sbxwrap

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/assets"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/profile"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
)

func profileCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "profile",
		Short: "Work with the sbxwrap profile",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "check",
		Short: "Validate the profile's config, kits and hook sources",
		Args:  cobra.NoArgs,
		Run: func(_ *cobra.Command, _ []string) {
			p, err := profile.Load()
			if err != nil {
				die("profile check", 1, err)
			}
			if p.Notice != "" {
				notice("profile check", p)
				return
			}
			if !p.Present() {
				dir, err := profile.Dir()
				check("profile check", err)
				fmt.Fprintf(os.Stderr, "sbxwrap profile check: no profile at %s\n", dir)
				return
			}
			core, err := assets.CoreKits()
			check("profile check", err)
			// sbx must see the kit as `sbx create --kit` does: the source's
			// `files: []` placeholder alone is rejected as an empty lifecycle.
			var errs []error
			validate := func(string) error { return nil }
			root, err := assets.Root(p.KitsDir())
			if err != nil {
				errs = append(errs, err)
			} else {
				validate = func(kit string) error {
					return sbx.Run("kit", "validate", filepath.Join(root, "kits", kit))
				}
			}
			errs = append(errs, profile.Check(p, core, validate)...)
			if len(errs) == 0 {
				fmt.Println("ok")
				return
			}
			for _, e := range errs {
				fmt.Fprintln(os.Stderr, e)
			}
			os.Exit(1)
		},
	})
	return cmd
}
