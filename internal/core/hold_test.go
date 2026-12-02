package core

import (
	"context"
	"slices"
	"testing"
	"time"
)

func TestHoldOnlyWhenDelayed(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	ch, err := fx.svc.Post(ctx, "hello")
	if err != nil {
		t.Fatal(err)
	}
	if _, held := fx.svc.HoldChange(ch, time.Now()); held {
		t.Error("held with publish.delay off")
	}
	fx.svc.Cfg.Publish.Delay = true
	fx.svc.Cfg.Publish.Hook = " "
	if _, held := fx.svc.HoldChange(ch, time.Now()); held {
		t.Error("held without a publish hook")
	}
	fx.svc.Cfg.Publish.Hook = "true"
	fol, err := fx.svc.Follow(ctx, "bob", "https://bob.example/twtxt.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, held := fx.svc.HoldChange(fol, time.Now()); held {
		t.Error("a follow started a hold: only new twts and replies do")
	}
}

func TestHoldFoldsChanges(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	svc := fx.svc
	svc.Cfg.Publish.Delay = true
	svc.Cfg.Publish.DelayFor.Duration = 3 * time.Minute
	t0 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)

	post, err := svc.Post(ctx, "helo")
	if err != nil {
		t.Fatal(err)
	}
	h, held := svc.HoldChange(post, t0)
	if !held || !h.Until.Equal(t0.Add(3*time.Minute)) || !svc.Held(post.Hash) {
		t.Fatalf("post: held %v until %v", held, h.Until)
	}
	if h.Due(t0.Add(2*time.Minute)) || h.Left(t0.Add(2*time.Minute)) != time.Minute {
		t.Errorf("due early: left %v", h.Left(t0.Add(2*time.Minute)))
	}

	// Anything else waits with it, without restarting the wait.
	fol, err := svc.Follow(ctx, "bob", "https://bob.example/twtxt.txt")
	if err != nil {
		t.Fatal(err)
	}
	h, held = svc.HoldChange(fol, t0.Add(time.Minute))
	if !held || !h.Until.Equal(t0.Add(3*time.Minute)) {
		t.Errorf("follow: held %v until %v", held, h.Until)
	}
	if h.Change.Action != "post" || h.Change.Hash != post.Hash || !slices.Contains(h.Change.Files, svc.Cfg.Me.FeedFile) {
		t.Errorf("follow changed what's published: %+v", h.Change)
	}

	// Editing the held twt restarts the wait and holds the new version.
	ed, err := svc.Edit(ctx, post.Hash, "hello", true)
	if err != nil {
		t.Fatal(err)
	}
	if ed.Was != post.Hash {
		t.Errorf("edit: Was = %q, want %q", ed.Was, post.Hash)
	}
	h, _ = svc.HoldChange(ed, t0.Add(2*time.Minute))
	if !h.Until.Equal(t0.Add(5*time.Minute)) || !svc.Held(ed.Hash) || svc.Held(post.Hash) || h.Change.Hash != ed.Hash {
		t.Errorf("edit: until %v, hashes %v, change %+v", h.Until, h.Hashes, h.Change)
	}

	// A second twt joins and restarts the wait.
	second, err := svc.Post(ctx, "and another")
	if err != nil {
		t.Fatal(err)
	}
	h, _ = svc.HoldChange(second, t0.Add(4*time.Minute))
	if !h.Until.Equal(t0.Add(7*time.Minute)) || len(h.Hashes) != 2 || h.Change.Hash != second.Hash {
		t.Errorf("second post: until %v, hashes %v", h.Until, h.Hashes)
	}

	// Deleting one leaves the other waiting; deleting both leaves nothing
	// to wait for.
	del, _ := svc.Delete(ctx, second.Hash)
	h, _ = svc.HoldChange(del, t0.Add(5*time.Minute))
	if h.Due(t0.Add(5*time.Minute)) || h.Change.Hash != ed.Hash {
		t.Errorf("one deleted: due, or change %+v", h.Change)
	}
	del, _ = svc.Delete(ctx, ed.Hash)
	h, _ = svc.HoldChange(del, t0.Add(6*time.Minute))
	if !h.Due(t0.Add(6*time.Minute)) || h.Change.Action != "delete" {
		t.Errorf("all deleted: until %v, change %+v", h.Until, h.Change)
	}

	ch, ok := svc.Release()
	if !ok || ch.Action != "delete" {
		t.Errorf("release: %v %+v", ok, ch)
	}
	if _, ok := svc.Holding(); ok {
		t.Error("still holding after release")
	}
}

// The hold is in the store: a restart (or the twtxter in the background)
// finds it.
func TestHoldPersists(t *testing.T) {
	fx := newFixture(t)
	fx.svc.Cfg.Publish.Delay = true
	post, _ := fx.svc.Post(context.Background(), "hello")
	fx.svc.HoldChange(post, time.Now())
	again := New(fx.svc.Cfg, fx.svc.Store, "test")
	if h, ok := again.Holding(); !ok || !slices.Equal(h.Hashes, []string{post.Hash}) {
		t.Errorf("after restart: holding %v %+v", ok, h)
	}
}

// A publish ends the hold, unless your feed changed after it started.
func TestPublishEndsHold(t *testing.T) {
	fx := newFixture(t)
	ctx := context.Background()
	svc := fx.svc
	svc.Cfg.Publish.Delay = true
	post, _ := svc.Post(ctx, "hello")
	svc.HoldChange(post, time.Now())

	gen := svc.gen.Load()
	next, _ := svc.Post(ctx, "posted while publishing")
	svc.HoldChange(next, time.Now())
	svc.published(gen, 1)
	if _, ok := svc.Holding(); !ok || !svc.Unpublished() {
		t.Error("a publish that started before the last change ended the hold")
	}

	if r := svc.RunHook(ctx, Change{Action: "test"}); r.Err != nil {
		t.Fatal(r.Err)
	}
	if _, ok := svc.Holding(); ok || svc.Unpublished() {
		t.Error("still holding (or unpublished) after a publish")
	}
}
