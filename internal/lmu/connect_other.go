//go:build !windows

package lmu

import "fmt"

// Connect is only functional on Windows (including Wine/Proton). On other platforms it always
// fails so the package still builds and its decoding logic can be unit tested.
func Connect() (*SharedMemory, error) {
	return nil, fmt.Errorf("%w: shared memory access requires Windows", ErrNotFound)
}
