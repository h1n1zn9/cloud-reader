package tunnel

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestFunnelLimits(t *testing.T) {
	ln, e := net.Listen("tcp", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	m := Manager{root: context.Background()}
	m.serveListener(ln, nil, make(chan error, 1))
	s := m.servers[0]
	defer m.listeners.Wait()
	defer s.Close()
	if s.ReadTimeout != 60*time.Second || s.MaxHeaderBytes != 1<<20 {
		t.Fatal("missing limits")
	}
}
