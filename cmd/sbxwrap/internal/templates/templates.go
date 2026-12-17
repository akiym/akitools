// Package templates builds template images with docker and loads them into
// the sbx template store for `sbxwrap templates`.
package templates

import (
	"fmt"
	"io"
	"os"
	"os/exec"
)

// ImageID returns the local docker image ID for name. It returns an error
// when the image does not exist.
func ImageID(name string) (string, error) {
	out, err := exec.Command("docker", "image", "inspect", "--format", "{{.Id}}", name).Output()
	if err != nil {
		return "", fmt.Errorf("docker image inspect %s: %w", name, err)
	}
	return string(out), nil
}

// BuildAndLoad runs build, which must tag image, and loads image into sbx
// only when the build changed it — a load re-imports every layer. out
// receives the load's output.
func BuildAndLoad(image string, build *exec.Cmd, out io.Writer) (loaded bool, err error) {
	before, _ := ImageID(image)
	if err := build.Run(); err != nil {
		return false, fmt.Errorf("docker build %s: %w", image, err)
	}
	after, err := ImageID(image)
	if err != nil {
		return false, err
	}
	if before == after {
		return false, nil
	}
	return true, Load(image, out)
}

// Load saves image to a temporary tar archive and loads it into sbx as a
// template under the same tag. out receives the commands' output.
func Load(image string, out io.Writer) error {
	archive, err := os.CreateTemp("", "sbx-template-*.tar")
	if err != nil {
		return err
	}
	if err := archive.Close(); err != nil {
		return err
	}
	defer func() { _ = os.Remove(archive.Name()) }()

	save := exec.Command("docker", "image", "save", image, "-o", archive.Name())
	save.Stdout, save.Stderr = out, os.Stderr
	if err := save.Run(); err != nil {
		return fmt.Errorf("docker image save %s: %w", image, err)
	}
	load := exec.Command("sbx", "template", "load", archive.Name())
	load.Stdout, load.Stderr = out, os.Stderr
	if err := load.Run(); err != nil {
		return fmt.Errorf("sbx template load %s: %w", image, err)
	}
	return nil
}

// Command returns an exec.Cmd wired to this process's stdout/stderr.
func Command(name string, args ...string) *exec.Cmd {
	cmd := exec.Command(name, args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	return cmd
}
