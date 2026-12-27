//go:build !unix

package legacy

import "os"

func openLocalFile(path string) (*os.File, error) {
	return os.Open(path)
}
