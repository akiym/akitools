//go:build darwin

package worktree

// -c makes cp clone through clonefile(2), so an APFS volume shares the data
// blocks instead of duplicating them: a node_modules of any size costs
// nothing until something writes to it.
func copyArgs(src, dst string) []string {
	return []string{"-Rc", src, dst}
}

// cp -c fails outright off APFS rather than degrading, so the plain copy is
// retried explicitly.
func retryArgs(src, dst string) []string {
	return []string{"-R", src, dst}
}
