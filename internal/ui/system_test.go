package ui

import (
	"testing"

	"git.mills.io/fastidious/twtxter/internal/config"
	"git.mills.io/fastidious/twtxter/internal/core"
)

// A system file on this computer (/etc/twtxter.conf) mustn't change what
// the tests see.
func init() { config.SystemFiles = nil }

// The view of everyone where your account is: the Pod view on a pod, the
// Local view on a server.
func TestViewName(t *testing.T) {
	for _, tc := range []struct {
		ix   *core.Index
		want string
	}{
		{&core.Index{OnPod: true}, "Pod"},
		{&core.Index{Local: true}, "Local"},
		{&core.Index{OnPod: true, Local: true}, "Pod"},
		{nil, "Pod"},
	} {
		if got := viewName(tc.ix, vPod); got != tc.want {
			t.Errorf("%+v: %q", tc.ix, got)
		}
	}
	if got := viewName(&core.Index{Local: true}, vTimeline); got != "Timeline" {
		t.Errorf("timeline: %q", got)
	}
}
