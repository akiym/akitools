package sbxwrap

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/launcher"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/profile"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/sbx"
	"github.com/akiym/akitools/cmd/sbxwrap/internal/templates"
)

// templatesCommand builds the profile's [[templates]] with docker and loads
// the ones whose image changed into sbx.
func templatesCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "templates",
		Short: "Build the profile's template images and load changed ones into sbx",
		Args:  cobra.NoArgs,
		Run: func(_ *cobra.Command, _ []string) {
			p, err := profile.Load()
			if err != nil {
				die("templates", 2, err)
			}
			notice("templates", p)
			if !p.Present() || len(p.Templates) == 0 {
				fmt.Fprintln(os.Stderr, "sbxwrap templates: the profile defines no templates; nothing to build")
				return
			}
			check("templates", os.Setenv("SBX_NO_TELEMETRY", "1"))
			warnWritableProfile(p.Dir)
			for _, t := range p.Templates {
				resolved, err := p.Build(t)
				check("templates", err)
				build := templates.Command("docker", buildArgs(resolved, t)...)
				loaded, err := templates.BuildAndLoad(t.Name, build, os.Stdout)
				check("templates", err)
				if !loaded {
					fmt.Fprintf(os.Stderr, "%s is unchanged; skipping template load\n", t.Name)
				}
			}
		},
	}
}

// warnWritableProfile says so when a sandbox mounts the profile read-write:
// the Dockerfile about to be built on the host, with the secrets the profile
// names, is then whatever the agent there left. Not being able to list the
// sandboxes is no reason to refuse a build.
func warnWritableProfile(profileDir string) {
	sandboxes, err := sbx.List()
	if err != nil {
		return
	}
	for _, sb := range sandboxes {
		if mount, inside := launcher.ProfileMount(profileDir, sb.Workspaces); inside {
			fmt.Fprintf(os.Stderr, "sbxwrap templates: the profile (%s) is inside the workspace %s of sandbox %s; "+
				"its agent can change the Dockerfile built here and read the build's secrets\n", profileDir, mount, sb.Name)
			return
		}
	}
}

// buildArgs returns the docker arguments building t from its resolved paths.
func buildArgs(b profile.Build, t profile.Template) []string {
	args := []string{"build", "-f", b.Dockerfile, "-t", t.Name}
	for _, s := range b.Secrets {
		args = append(args, "--secret", s)
	}
	for _, a := range t.BuildArgs {
		args = append(args, "--build-arg", a)
	}
	return append(args, "--target", t.Target, "--progress=plain", b.Context)
}
