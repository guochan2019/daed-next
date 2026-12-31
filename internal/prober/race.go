package prober

import (
	"context"
	"net/netip"
	"time"
)

// Limit work per node and alternate families. Only addresses that already
// passed the all-records validation in resolvePublicProbeIPs reach this path.
func dialOrder(ips []netip.Addr) []netip.Addr {
	var order []netip.Addr
	var families [2][]netip.Addr
	seen := map[netip.Addr]bool{}
	for _, ip := range ips {
		ip = ip.Unmap()
		if seen[ip] {
			continue
		}
		seen[ip] = true
		index := 0
		if ip.Is4() != ips[0].Unmap().Is4() {
			index = 1
		}
		families[index] = append(families[index], ip)
	}
	for i := 0; i < 6; i++ {
		for _, family := range families {
			if i < len(family) && len(order) < 6 {
				order = append(order, family[i])
			}
		}
	}
	return order
}

func raceAddresses(parent context.Context, ips []netip.Addr, base Result, dial func(context.Context, netip.Addr, time.Duration) Result) Result {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	ips = dialOrder(ips)
	deadline, _ := ctx.Deadline()
	results := make(chan Result, len(ips))
	active := 0
	best := base
	// Start the next candidate immediately after a failed attempt and stagger
	// only when the previous address has not yet returned.
	launch := func() {
		ip := ips[0]
		active++
		rounds := (len(ips) + active) / 2
		budget := time.Until(deadline) / time.Duration(rounds)
		ips = ips[1:]
		go func() {
			attempt, stop := context.WithTimeout(ctx, budget)
			defer stop()
			results <- dial(attempt, ip, budget)
		}()
	}
	for len(ips) > 0 || active > 0 {
		if ctx.Err() != nil {
			if best.Status == "error" {
				best.Error = ctx.Err().Error()
			}
			break
		}
		if active == 0 {
			launch()
		}
		var delay <-chan time.Time
		if active < 2 && len(ips) > 0 {
			delay = time.After(min(200*time.Millisecond, time.Until(deadline)/4))
		}
		select {
		case <-ctx.Done():
			if best.Status == "error" {
				best.Error = ctx.Err().Error()
			}
			return best
		case <-delay:
			launch()
		case result := <-results:
			active--
			if result.Status == "ok" && result.Method != "tls-alert" {
				return result
			}
			if best.Status == "error" || result.Status == "ok" {
				best = result
			}
			if len(ips) > 0 && ctx.Err() == nil {
				launch()
			}
		}
	}
	return best
}
