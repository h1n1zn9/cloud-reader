package tunnel

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestListenerFailureRequestsRestart(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	m := &Manager{root: ctx, status: Status{Connected: true, Warning: "funnel unavailable"}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	failures := make(chan error, 2)
	m.serveListener(ln, nil, failures)
	if !m.waitForFailure(failures) {
		t.Fatal("no retry")
	}
	st := m.Status()
	if st.Connected || st.State != "restarting" || st.LastError == "" || st.Warning == "" {
		t.Fatal(st)
	}
	cancel()
	if m.waitForFailure(failures) {
		t.Fatal("retry on shutdown")
	}
}
