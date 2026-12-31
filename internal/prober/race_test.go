package prober

import (
	"context"
	"net/netip"
	"testing"
	"time"
)

func TestAddressOrderBounded(t *testing.T) {
	ips := []netip.Addr{}
	for i := 0; i < 9; i++ {
		ips = append(ips, netip.AddrFrom4([4]byte{192, 0, 2, byte(i)}))
	}
	v6 := netip.MustParseAddr("2001:db8::1")
	ips = append(ips, ips[0], v6)
	got := dialOrder(ips)
	if len(got) != 6 || got[1] != v6 || got[2] != ips[1] {
		t.Fatal(got)
	}
}
func TestHealthyAddressCancelsStalledAttempt(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	a, b := netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("2001:db8::1")
	done := make(chan struct{})
	got := raceAddresses(ctx, []netip.Addr{a, b}, Result{Status: "error"}, func(ctx context.Context, ip netip.Addr, _ time.Duration) Result {
		if ip == a {
			<-ctx.Done()
			close(done)
			return Result{Status: "error"}
		}
		return Result{Status: "ok", Alive: true}
	})
	if !got.Alive {
		t.Fatal(got)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stalled attempt did not stop")
	}
}
