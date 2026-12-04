package prober

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"testing"
	"time"

	"daed-next/internal/model"
)

func TestEntryBatchOneProcess(t *testing.T) {
	if os.Getenv("DAESTUDIO_TEST_BATCH_CHILD") == "1" {
		if processEntryRequest(os.Stdin, os.Stdout, true) != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
	req := entryRequest{Timeout: time.Second, Mark: 256}
	for i := range 40 {
		req.Nodes = append(req.Nodes, model.Node{ID: fmt.Sprint(i), Address: "127.0.0.1", Port: 443})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestEntryBatchOneProcess$")
	cmd.Env = append(os.Environ(), "DAESTUDIO_TEST_BATCH_CHILD=1")
	results, err := req.execute(cmd)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range results {
		if r.ID != req.Nodes[i].ID || r.Alive || r.Error == "" {
			t.Fatalf("unexpected result %+v", r)
		}
	}
	if !remoteTLSAlert(tls.AlertError(112)) || remoteTLSAlert(errors.New("timeout")) {
		t.Fatal("TLS alert classification")
	}
}

func TestEntryRetriesSecondAddressAndAcceptsRemoteAlert(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		c, err := listener.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(2 * time.Second))
		header := make([]byte, 5)
		if _, err := io.ReadFull(c, header); err != nil {
			return
		}
		if _, err := io.CopyN(io.Discard, c, int64(header[3])*256+int64(header[4])); err != nil {
			return
		}
		time.Sleep(8 * time.Millisecond)
		c.Write([]byte{21, 3, 3, 0, 2, 2, 112})
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	n := model.Node{Address: "test.invalid", Protocol: "trojan", Port: listener.Addr().(*net.TCPAddr).Port}
	result := probeResolved(ctx, n, []netip.Addr{netip.IPv6Loopback(), netip.MustParseAddr("127.0.0.1")}, &net.Dialer{}, Result{Status: "error"})
	if !result.Alive || result.Method != "tls-alert" || result.LatencyMs < 2 {
		t.Fatalf("expected remote TLS alert on second address: %+v", result)
	}
}
