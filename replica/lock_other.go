//go:build !unix && !windows

package replica

// On platforms without a supported file lock the guard is a no-op: do not run
// two replicas on the same log there.
type fileLock struct{}

func lockFile(path string) (*fileLock, error) { return &fileLock{}, nil }

func (l *fileLock) unlock() {}
