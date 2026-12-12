package pairs

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pcloudsync/internal/lease"
	"pcloudsync/internal/pcloudapi"
	"pcloudsync/internal/pcloudapi/pcloudfake"
)

// TestDevicesSerializeOnTheAccountLease: three devices with their own pair
// folders and workdirs, one cloud folder, real lease manager on a fake pCloud
// API. Runs never overlap, and all devices converge.
func TestDevicesSerializeOnTheAccountLease(t *testing.T) {
	_, srv := pcloudfake.New()
	defer srv.Close()
	api := pcloudapi.New(srv.URL, "good")
	api.MinInterval = 0
	base := newRig(t, TwoWay, "")
	initPair(t, base, 3)

	var running, overlap int32
	var wg sync.WaitGroup
	devices := []*rig{base}
	for i := 0; i < 2; i++ {
		d := newRig(t, TwoWay, "")
		d.r.Config, d.r.PasswordCommand, d.remote = base.r.Config, base.r.PasswordCommand, base.remote
		if res := d.run(Init); res.Outcome != OK {
			t.Fatalf("device %d init: %+v", i, res)
		}
		devices = append(devices, d)
	}
	for i, d := range devices {
		d.r.Lease = &observedLeaser{inner: ManagerLeaser{M: &lease.Manager{API: api, Device: "dev" + string(rune('a'+i)),
			TTL: time.Minute, Poll: 20 * time.Millisecond}}, running: &running, overlap: &overlap}
		put(t, d.local, "from-"+d.r.Name+string(rune('a'+i))+".txt", "x")
	}
	for round := 0; round < 2; round++ {
		for _, d := range devices {
			wg.Add(1)
			go func(d *rig) {
				defer wg.Done()
				if res := d.run(Run); res.Outcome != OK {
					t.Errorf("run: %+v", res)
				}
			}(d)
		}
		wg.Wait()
	}
	if overlap != 0 {
		t.Fatal("two devices ran at the same time")
	}
	for _, d := range devices {
		for i := range devices {
			if get(d.local, "from-docs"+string(rune('a'+i))+".txt") != "x" {
				t.Fatalf("device did not converge")
			}
		}
	}
}

type observedLeaser struct {
	inner            Leaser
	running, overlap *int32
}

type observedHeld struct {
	Held
	o *observedLeaser
}

func (o *observedLeaser) Acquire(ctx context.Context, tree string) (Held, error) {
	h, err := o.inner.Acquire(ctx, tree)
	if err != nil {
		return nil, err
	}
	if atomic.AddInt32(o.running, 1) > 1 {
		atomic.StoreInt32(o.overlap, 1)
	}
	return observedHeld{h, o}, nil
}

func (h observedHeld) Release(ctx context.Context) error {
	atomic.AddInt32(h.o.running, -1)
	return h.Held.Release(ctx)
}
