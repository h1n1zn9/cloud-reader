package tunnel

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tailscale.com/tsnet"
)

type Status struct {
	State     string `json:"state,omitempty"`
	Warning   string `json:"warning,omitempty"`
	LastError string `json:"lastError,omitempty"`

	Enabled   bool   `json:"enabled"`
	Connected bool   `json:"connected"`
	Mode      string `json:"mode"` // "disabled" | "connecting" | "funnel" | "tailnet-https" | "tailnet-http" | "error"
	Hostname  string `json:"hostname,omitempty"`
	DNSName   string `json:"dnsName,omitempty"`
	IP        string `json:"ip,omitempty"`
	URL       string `json:"url,omitempty"`
	Error     string `json:"error,omitempty"`
}

type Manager struct {
	root      context.Context
	cancel    context.CancelFunc
	closed    bool
	done      chan struct{}
	mu        sync.RWMutex
	status    Status
	tsSrv     *tsnet.Server
	listeners sync.WaitGroup
	servers   []*http.Server
}

func NewDisabled() *Manager {
	return &Manager{
		status: Status{Enabled: false, Mode: "disabled"},
	}
}

func HasExistingState(dataDir string) bool {
	_, err := os.Stat(filepath.Join(dataDir, "tsnet", "tailscaled.state"))
	return err == nil
}

// StartAsync launches embedded Tailscale (tsnet) in the background with zero root / zero TUN device required.
func StartAsync(dataDir, hostname, authKey string, useFunnel bool, handler http.Handler) *Manager {
	if hostname == "" {
		hostname = "cloudreader"
	}
	m := &Manager{
		status: Status{
			Enabled:  true,
			Mode:     "connecting",
			Hostname: hostname,
		},
	}

	stateDir := filepath.Join(dataDir, "tsnet")
	_ = os.MkdirAll(stateDir, 0o700)

	tsSrv := &tsnet.Server{
		Hostname: hostname,
		Dir:      stateDir,
		AuthKey:  authKey,
		Logf:     func(string, ...any) {}, // keep console clean
	}
	m.tsSrv = tsSrv

	m.root, m.cancel = context.WithCancel(context.Background())
	m.done = make(chan struct{})
	go func() {
		defer close(m.done)
		delay := 2 * time.Second
		for {
			if !m.run(tsSrv, useFunnel, handler) {
				return
			}
			m.mu.Lock()
			if m.closed {
				m.mu.Unlock()
				return
			}
			m.tsSrv = nil
			servers := m.servers
			m.servers = nil
			m.mu.Unlock()
			for _, hs := range servers {
				_ = hs.Close()
			}
			m.listeners.Wait()
			tsSrv.Close()
			select {
			case <-m.root.Done():
				return
			case <-time.After(delay):
				delay = min(2*delay, time.Minute)
			}
			m.mu.Lock()
			if m.closed {
				m.mu.Unlock()
				return
			}
			tsSrv = &tsnet.Server{Hostname: hostname, Dir: stateDir, AuthKey: authKey, Logf: func(string, ...any) {}}
			m.tsSrv = tsSrv
			m.mu.Unlock()
		}
	}()
	return m
}

func (m *Manager) run(tsSrv *tsnet.Server, useFunnel bool, handler http.Handler) bool {
	log.Printf("[Tunnel] 正在啟動內建 Tailscale (tsnet) 穿透，節點名稱: %s ...", tsSrv.Hostname)

	ctx, cancel := context.WithTimeout(m.root, 60*time.Second)
	defer cancel()

	st, err := tsSrv.Up(ctx)
	if err != nil {
		log.Printf("[Tunnel] Tailscale 連線失敗: %v", err)
		m.setStatus(Status{
			Enabled:  true,
			Mode:     "error",
			Hostname: tsSrv.Hostname,
			State:    "restarting", LastError: err.Error(), Error: err.Error(),
		})
		return true
	}

	cancel()
	failures := make(chan error, 2)
	warning := ""
	dnsName := ""
	if st != nil && st.Self != nil {
		dnsName = strings.TrimSuffix(st.Self.DNSName, ".")
	}
	ipStr := ""
	if st != nil && len(st.TailscaleIPs) > 0 {
		ipStr = st.TailscaleIPs[0].String()
	}
	hasCertDomain := st != nil && len(st.CertDomains) > 0

	var (
		mode      = "tailnet-http"
		publicURL = ""
	)

	// 1. Optional Public Funnel Mode (no Tailscale VPN needed on iPhone!)
	if useFunnel {
		ln, err := tsSrv.ListenFunnel("tcp", ":443")
		if err != nil {
			warning = fmt.Sprintf("Funnel unavailable, tailnet only: %v", err)
			log.Printf("[Tunnel] Funnel 啟動失敗（請確認 Tailscale 後台已開啟 HTTPS 與 Funnel ACL）: %v，自動降級為私有 Tailnet 模式", err)
		} else {
			mode = "funnel"
			if dnsName != "" {
				publicURL = "https://" + dnsName
			}
			m.serveListener(ln, handler, failures)
			log.Printf("[Tunnel] ✅ Tailscale Funnel 公開 HTTPS 穿透已就緒: %s (iPhone 免開 VPN 即可連線！)", publicURL)
		}
	}

	// 2. Private Tailnet Listeners (always start HTTP :80; start HTTPS :443 if CertDomains enabled)
	if mode != "funnel" {
		if hasCertDomain && dnsName != "" {
			if tlsLn, err := tsSrv.ListenTLS("tcp", ":443"); err == nil {
				mode = "tailnet-https"
				publicURL = "https://" + dnsName
				m.serveListener(tlsLn, handler, failures)
				log.Printf("[Tunnel] ✅ Tailscale 私有 HTTPS 穿透已就緒: %s", publicURL)
			} else {
				log.Printf("[Tunnel] HTTPS :443 啟動略過: %v", err)
			}
		}

		if httpLn, err := tsSrv.Listen("tcp", ":80"); err == nil {
			if publicURL == "" {
				if dnsName != "" {
					publicURL = "http://" + dnsName
				} else if ipStr != "" {
					publicURL = "http://" + ipStr
				}
			}
			m.serveListener(httpLn, handler, failures)
			log.Printf("[Tunnel] ✅ Tailscale 私有 HTTP 穿透已就緒: http://%s (IP: %s)", firstNonEmpty(dnsName, ipStr), ipStr)
		} else if publicURL == "" {
			m.setStatus(Status{
				Enabled:  true,
				Mode:     "error",
				Hostname: tsSrv.Hostname,
				Warning:  warning, State: "restarting", LastError: err.Error(), Error: fmt.Sprintf("listen failed: %v", err),
			})
			return true
		}
	}

	m.setStatus(Status{
		Enabled:   true,
		Connected: true, State: "connected", Warning: warning,
		Mode:     mode,
		Hostname: tsSrv.Hostname,
		DNSName:  dnsName,
		IP:       ipStr,
		URL:      publicURL,
	})
	return m.waitForFailure(failures)
}

func (m *Manager) waitForFailure(failures <-chan error) bool {
	select {
	case <-m.root.Done():
		return false
	case err := <-failures:
		if m.root.Err() != nil {
			return false
		}
		st := m.Status()
		st.Connected = false
		st.URL = ""
		st.State = "restarting"
		st.LastError = err.Error()
		st.Error = err.Error()
		m.setStatus(st)
		log.Printf("[Tunnel] listener error: %v", err)
		return true
	}
}

func (m *Manager) serveListener(ln net.Listener, handler http.Handler, failures chan<- error) {
	hs := &http.Server{
		Handler:           handler,
		ReadTimeout:       60 * time.Second,
		MaxHeaderBytes:    1 << 20,
		ReadHeaderTimeout: 15 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		ln.Close()
		return
	}
	m.listeners.Add(1)
	m.servers = append(m.servers, hs)
	m.mu.Unlock()

	go func() {
		defer m.listeners.Done()
		err := hs.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) || m.root.Err() != nil {
			return
		}
		if err == nil {
			err = errors.New("listener stopped unexpectedly")
		}
		// One failure is sufficient for the entire generation.
		select {
		case failures <- err:
		case <-m.root.Done():

		}
	}()
}

func (m *Manager) setStatus(s Status) {
	m.mu.Lock()
	if !m.closed {
		m.status = s
	}
	m.mu.Unlock()
}

func (m *Manager) Status() Status {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.status
}

func (m *Manager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	m.status = Status{Mode: "disabled"}
	if m.cancel != nil {
		m.cancel()
	}
	m.mu.Unlock()
	if m.done != nil {
		<-m.done
	}
	m.mu.Lock()
	servers := m.servers
	tsSrv := m.tsSrv
	m.servers = nil
	m.tsSrv = nil
	m.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, hs := range servers {
		if hs.Shutdown(ctx) != nil {
			_ = hs.Close()
		}
	}
	m.listeners.Wait()
	if tsSrv != nil {
		_ = tsSrv.Close()
	}
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
