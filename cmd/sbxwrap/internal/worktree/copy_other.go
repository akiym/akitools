//go:build !darwin

package worktree

// --reflink=auto already falls back to a full copy when the filesystem cannot
// reflink, so there is nothing to retry. This path exists for development and
// tests; the host that runs sbxwrap is macOS.
func copyArgs(src, dst string) []string {
	return []string{"-a", "--reflink=auto", src, dst}
}

func retryArgs(src, dst string) []string {
	return nil
}
