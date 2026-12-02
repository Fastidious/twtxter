//go:build !unix

package background

import (
	"os"
	"time"
)

// Supported reports that twtxter can't hide in the background here.
func Supported() error { return ErrUnsupported }

// Here returns no terminal here.
func Here() Terminal { return Terminal{} }

// Start fails here.
func Start(string, []string, Terminal, *os.File, *os.File) error { return ErrUnsupported }

// Hold fails here.
func Hold(string) (func(), error) { return nil, ErrUnsupported }

func lockHeld(string) (bool, error) { return false, nil }

// WaitParent returns at once here.
func WaitParent(time.Duration) {}

// Gone reports true here.
func (t Terminal) Gone(*os.File) bool { return true }

func terminate(int, bool) error { return ErrUnsupported }
