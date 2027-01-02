package main

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

type commentDeliveryStartupProbe struct {
	called  chan int32
	stalled chan int32
	cancel  context.CancelFunc
}

func (p *commentDeliveryStartupProbe) DrainCommentDeliveryObligations(ctx context.Context, batch int32) error {
	p.called <- batch
	if p.cancel != nil {
		p.cancel()
	}
	return ctx.Err()
}

func (p *commentDeliveryStartupProbe) DrainTaskCommentHandoffs(ctx context.Context, batch int32) error {
	if p.stalled != nil {
		p.stalled <- batch
		<-ctx.Done()
	}
	return ctx.Err()
}

func TestCommentDeliverySweeperKeepsDrainingDuringSlowHandoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		probe := &commentDeliveryStartupProbe{called: make(chan int32, 3), stalled: make(chan int32, 1)}
		go runCommentDeliveryObligationSweeper(ctx, probe)
		synctest.Wait()
		if len(probe.stalled) != 1 || len(probe.called) != 1 {
			t.Fatal("the two queues did not start independently")
		}
		time.Sleep(5 * time.Second)
		synctest.Wait()
		if len(probe.called) != 2 {
			t.Fatal("an unfinished handoff blocked the next obligation sweep")
		}
	})
}

func TestCommentDeliverySweeperDrainsAtStartup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	probe := &commentDeliveryStartupProbe{called: make(chan int32, 1), cancel: cancel}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runCommentDeliveryObligationSweeper(ctx, probe)
	}()
	select {
	case batch := <-probe.called:
		if batch <= 0 || batch > 50 {
			t.Fatalf("startup batch=%d, want bounded positive batch", batch)
		}
	case <-time.After(time.Second):
		t.Fatal("startup recovery waited for the periodic tick")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancelled sweeper did not exit")
	}
}
