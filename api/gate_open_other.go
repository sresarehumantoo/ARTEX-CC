//go:build !linux

package api

import "errors"

// The runner drops privileges only on Linux.
func asExecutor(int, int, func() error) error {
	return errors.New("acting as the executor needs Linux")
}
