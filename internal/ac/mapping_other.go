//go:build !windows

package ac

import "errors"

// openMapping is only functional on Windows (including Wine/Proton). On other platforms it
// always fails so the package still builds and its decoding logic can be unit tested.
func openMapping(names []string) ([]byte, func() error, error) {
	return nil, nil, errors.New("shared memory access requires Windows")
}
