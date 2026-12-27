//go:build !darwin

package legacy

import "os"

func publishWithoutReplacement(root *os.Root, from, to string) error {
	return root.Link(from, to)
}
