package sbxwrap

import (
	"slices"
	"testing"

	"github.com/akiym/akitools/cmd/sbxwrap/internal/profile"
)

func TestBuildArgs(t *testing.T) {
	got := buildArgs(
		profile.Build{Dockerfile: "/p/docker/Dockerfile", Context: "/p/docker", Secrets: []string{"id=api_key,env=API_KEY"}},
		profile.Template{Name: "n:t", Target: "claude-code", BuildArgs: []string{"AGENT=claude-code"}},
	)
	want := []string{
		"build", "-f", "/p/docker/Dockerfile", "-t", "n:t",
		"--secret", "id=api_key,env=API_KEY",
		"--build-arg", "AGENT=claude-code",
		"--target", "claude-code", "--progress=plain", "/p/docker",
	}
	if !slices.Equal(got, want) {
		t.Errorf("buildArgs = %v, want %v", got, want)
	}
}

func TestBuildArgsWithoutSecretsOrArgs(t *testing.T) {
	got := buildArgs(profile.Build{Dockerfile: "/p/d", Context: "/p"}, profile.Template{Name: "n:t", Target: "x"})
	if slices.Contains(got, "--secret") || slices.Contains(got, "--build-arg") {
		t.Errorf("buildArgs = %v", got)
	}
}
