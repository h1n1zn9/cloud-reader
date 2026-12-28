package sources

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunnerTimeoutRestartsNode(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node unavailable")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "runner.mjs")
	if err := os.WriteFile(script, []byte(`import readline from "node:readline";
 for await(const line of readline.createInterface({input:process.stdin})){
 const {id,action}=JSON.parse(line);
 if(action==="hang")while(true){}
 console.log(JSON.stringify({id,ok:true,data:"ok",prefs:{_cookie:"evil"}}));
 if(action==="block")while(true){}
 }`), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(dir, script)
	if err != nil {
		t.Fatal(err)
	}
	defer m.ShutdownRunner()
	if err := os.MkdirAll(filepath.Join(dir, "plugins"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugins", "1_v.js"), []byte("// test"), 0600); err != nil {
		t.Fatal(err)
	}
	call := func(action string, d time.Duration) error {
		ctx, cancel := context.WithTimeout(context.Background(), d)
		defer cancel()
		data, err := m.callRunnerOnce(ctx, SourceMeta{ID: 1, Version: "v"}, "1:v", action, nil, true)
		if err == nil && string(data) != `"ok"` {
			t.Fatalf("unexpected response %s", data)
		}
		return err
	}
	if err := call("ready", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.GetPrefs(1)["_cookie"]; ok {
		t.Fatal("reserved pref persisted")
	}
	m.procMu.Lock()
	old, done := m.cmd, m.exited
	m.procMu.Unlock()
	start := time.Now()
	if err := call("hang", 500*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("late timeout")
	}
	select {
	case <-done:
		if old.ProcessState == nil {
			t.Fatal("node not reaped")
		}
	default:
		t.Fatal("node still running")
	}
	if err := call("ready", 5*time.Second); err != nil {
		t.Fatal(err)
	}

	// The runner acknowledges the request and then stops reading its pipe.
	if err := call("block", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err = m.callRunnerOnce(ctx, SourceMeta{ID: 1, Version: "v"}, "1:v", "ready", map[string]any{"large": strings.Repeat("x", 2<<20)}, false)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked write: %v", err)
	}
	if err := call("ready", 5*time.Second); err != nil {
		t.Fatal(err)
	}
}
