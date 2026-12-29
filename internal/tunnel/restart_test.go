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
	m := &Manager{root: ctx, status: Status{Connected: true, URL: "https://stale", Warning: "funnel unavailable"}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	failures := make(chan error, 2)
	m.serveListener(ln, nil, failures)
	second, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m.serveListener(second, nil, failures)
	second.Close()
	defer m.Close()
	if !m.waitForFailure(failures) {
		t.Fatal("no retry")
	}
	st := m.Status()
	if st.URL != "" || st.Connected || st.State != "restarting" || st.LastError == "" || st.Warning == "" {
		t.Fatal(st)
	}
	cancel()
	if m.waitForFailure(failures) {
		t.Fatal("retry on shutdown")
	}
}
