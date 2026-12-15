package ui

import "git.mills.io/fastidious/twtxter/internal/config"

// A system file on this computer (/etc/twtxter.conf) mustn't change what
// the tests see.
func init() { config.SystemFiles = nil }
