package pod

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"time"
)

// quiet is how long the event stream may say nothing: the pod pings every
// 25 seconds, so a longer silence means the connection died.
const quiet = 70 * time.Second

// ErrStreamEnded is how Events ends when the pod closed the stream, as it
// does when it restarts or the app is disconnected.
var ErrStreamEnded = errors.New("the pod closed the event stream")

// Events follows what happens on the pod, calling on for each event with
// its name ("twts.new", "read", …), pings aside. The first says the stream
// is open. It returns when ctx ends or the stream does.
func (c *Client) Events(ctx context.Context, on func(event string)) error {
	return c.events(ctx, quiet, on)
}

func (c *Client) events(ctx context.Context, quiet time.Duration, on func(string)) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	dead := time.AfterFunc(quiet, func() { cancel(ErrStreamEnded) })
	defer dead.Stop()
	res, err := c.request(ctx, "GET", "/api/events", nil)
	if err != nil {
		return cause(ctx, err)
	}
	defer res.Body.Close()
	r := bufio.NewReader(res.Body)
	for {
		line, long, err := r.ReadLine()
		if err != nil {
			return cause(ctx, ErrStreamEnded)
		}
		dead.Reset(quiet)
		for long { // an event's data can be long; only its name matters
			if _, long, err = r.ReadLine(); err != nil {
				return cause(ctx, ErrStreamEnded)
			}
		}
		if name, ok := bytes.CutPrefix(line, []byte("event: ")); ok && string(name) != "ping" {
			on(string(name))
		}
	}
}

// cause is why ctx ended, if it did, else err.
func cause(ctx context.Context, err error) error {
	if c := context.Cause(ctx); c != nil {
		return c
	}
	return err
}
