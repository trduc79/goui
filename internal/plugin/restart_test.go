package plugin

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// The test binary doubles as a fake hub program: "start" launches a detached
// "serve", "serve" listens and writes its port to the state file, and "stop" tells
// it to quit. GOUI_FAKE_HUB names the state folder.
func TestMain(m *testing.M) {
	dir := os.Getenv("GOUI_FAKE_HUB")
	if dir == "" || len(os.Args) < 2 {
		os.Exit(m.Run())
	}
	state := filepath.Join(dir, "hub.json")
	switch os.Args[1] {
	case "start":
		c := exec.Command(os.Args[0], "serve")
		c.Env = os.Environ()
		if err := c.Start(); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	case "serve":
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			os.Exit(1)
		}
		port := l.Addr().(*net.TCPAddr).Port
		b, _ := json.Marshal(map[string]int{"port": port, "pid": os.Getpid()})
		_ = os.WriteFile(state, b, 0o600)
		for {
			c, err := l.Accept()
			if err != nil {
				os.Exit(0)
			}
			buf := make([]byte, 4)
			n, _ := c.Read(buf)
			c.Close()
			if string(buf[:n]) == "bye" {
				_ = os.Remove(state)
				l.Close()
				os.Exit(0)
			}
		}
	case "stop":
		b, err := os.ReadFile(state)
		if err != nil {
			os.Exit(0)
		}
		var st struct{ Port int }
		_ = json.Unmarshal(b, &st)
		c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(st.Port)))
		if err == nil {
			_, _ = c.Write([]byte("bye"))
			c.Close()
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestRestartHub(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GOUI_FAKE_HUB", dir)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	m := &Manifest{Name: "fake", Hub: &HubSpec{
		StateDir: dir, StateFile: "hub.json", PortKey: "port",
		Start: []string{"start"}, Stop: []string{"stop"}, StartTimeout: "20s",
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	// Not running: a restart just starts it.
	if err := m.RestartHub(ctx, exe); err != nil {
		t.Fatalf("restart of a stopped hub: %v", err)
	}
	port1, ok := m.Alive()
	if !ok {
		t.Fatal("hub is not alive after the first restart")
	}
	// Running: it is stopped, then started again on a new port.
	if err := m.RestartHub(ctx, exe); err != nil {
		t.Fatalf("restart of a running hub: %v", err)
	}
	port2, ok := m.Alive()
	if !ok {
		t.Fatal("hub is not alive after the second restart")
	}
	if port1 == port2 {
		t.Logf("same port %d reused (possible but unlikely)", port1)
	}
	// Clean up the fake hub.
	_ = exec.Command(exe, "stop").Run()
	// A manifest without a stop command cannot be restarted.
	m2 := &Manifest{Name: "nostop", Hub: &HubSpec{StateDir: dir, StateFile: "hub.json", PortKey: "port"}}
	if err := m2.RestartHub(ctx, exe); err == nil {
		t.Error("restart without a stop command must fail")
	}
}
