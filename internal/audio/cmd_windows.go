//go:build windows

package audio

import "os/exec"

// On Windows only the direct child process is terminated on cancellation;
// grandchild processes spawned by that child are not terminated automatically.
func configureCommandGroup(_ *exec.Cmd) {}
