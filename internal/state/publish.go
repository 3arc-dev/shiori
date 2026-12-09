package state

import "os"

// Linking publishes the complete inode atomically without replacing an
// existing sequence. The caller removes the temporary name after publication.
func publish(temporary, final string) error {
	return os.Link(temporary, final)
}
