//go:build !linux

package netguard

import (
	"errors"
	"io"
)

// Main is the guard. nftables is Linux's, and the guard only runs inside a Linux
// container: a cidx built for another system cannot be it.
func Main([]string, io.Reader, io.Writer) error {
	return errors.New("the network guard only runs on Linux")
}
