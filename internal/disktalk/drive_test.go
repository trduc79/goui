package disktalk

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// fakeFS is a drive that can be slow, hang until cancelled, hang for ever, or fail.
type fakeFS struct {
	OSFS
	mu        sync.Mutex
	createLag time.Duration
	hang      string // "create", "write", "close": block until released
	release   chan struct{}
	deaf      bool // ignore release (a call that cannot be cancelled)
	failWith  error
	writes    int
}

func newFakeFS() *fakeFS { return &fakeFS{release: make(chan struct{})} }

func (f *fakeFS) block(what string) {
	f.mu.Lock()
	h, deaf, rel := f.hang, f.deaf, f.release
	f.mu.Unlock()
	if h != what {
		return
	}
	if deaf {
		select {} // blocked for good
	}
	<-rel
}

func (f *fakeFS) Create(path string) (File, error) {
	f.mu.Lock()
	lag, fail := f.createLag, f.failWith
	f.mu.Unlock()
	time.Sleep(lag)
	if fail != nil {
		return nil, fail
	}
	f.block("create")
	file, err := f.OSFS.Create(path)
	if err != nil {
		return nil, err
	}
	return &fakeFile{File: file, fs: f}, nil
}

type fakeFile struct {
	File
	fs *fakeFS
}

func (w *fakeFile) Write(p []byte) (int, error) {
	w.fs.block("write")
	w.fs.mu.Lock()
	w.fs.writes++
	w.fs.mu.Unlock()
	return w.File.Write(p)
}

func (w *fakeFile) Close() error {
	w.fs.block("close")
	return w.File.Close()
}

func testDrive(f FS, mod func(*DriveConfig)) *Drive {
	cfg := DriveConfig{OpTimeout: 200 * time.Millisecond, Grace: 100 * time.Millisecond, IOBlock: 4}
	if mod != nil {
		mod(&cfg)
	}
	d := NewDrive(f, cfg)
	return d
}

func TestDriveWritesAndMeasures(t *testing.T) {
	fs := newFakeFS()
	fs.createLag = 20 * time.Millisecond
	d := testDrive(fs, nil)
	defer d.Close()
	path := filepath.Join(t.TempDir(), "a.gdk")
	lat, err := d.WriteFile(path, []byte("0123456789"))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if string(b) != "0123456789" || fs.writes != 3 { // 4-byte blocks
		t.Errorf("content %q, %d writes", b, fs.writes)
	}
	if lat.Create < 20*time.Millisecond || d.Health.State() != StateOK && d.Health.State() != StateSlow {
		t.Errorf("latency %v, state %s", lat, d.Health.State())
	}
	// The name exists now: create is CREATE_NEW and must fail.
	if _, err := d.WriteFile(path, []byte("x")); err == nil {
		t.Error("an existing name was overwritten")
	}
}

func TestDriveHangEndsOnCancel(t *testing.T) {
	fs := newFakeFS()
	fs.hang = "write"
	d := testDrive(fs, nil)
	defer d.Close()
	var cancelled int
	d.cancel = func(threadHandle) { // what CancelSynchronousIo does: the blocked call returns
		cancelled++
		fs.mu.Lock()
		fs.hang = ""
		fs.mu.Unlock()
		close(fs.release)
	}
	_, err := d.WriteFile(filepath.Join(t.TempDir(), "b.gdk"), []byte("data"))
	if !errors.Is(err, ErrStalled) || cancelled != 1 {
		t.Fatalf("err %v, cancelled %d", err, cancelled)
	}
	if d.Health.State() != StateStalled {
		t.Errorf("state %s", d.Health.State())
	}
	if d.Health.Info().Stuck != 0 {
		t.Error("a cancelled call must not count as stuck")
	}
	if d.Health.ProbeDelay() != 30*time.Second {
		t.Errorf("probe delay %v", d.Health.ProbeDelay())
	}
	// The drive works again afterwards (a new file name).
	if _, err := d.WriteFile(filepath.Join(t.TempDir(), "c.gdk"), []byte("data")); err != nil {
		t.Fatal(err)
	}
	if d.Health.State() == StateStalled {
		t.Error("state did not recover")
	}
}

func TestDriveAbandonsAWorkerThatNeverReturns(t *testing.T) {
	fs := newFakeFS()
	fs.hang, fs.deaf = "create", true
	d := testDrive(fs, func(c *DriveConfig) { c.MaxStuck = 2 })
	defer d.Close()
	d.cancel = func(threadHandle) {} // the cancel does nothing
	dir := t.TempDir()
	for i := 0; i < 2; i++ {
		if _, err := d.WriteFile(filepath.Join(dir, "x"), []byte("d")); !errors.Is(err, ErrStalled) {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	if d.Health.State() != StateDown || d.Health.Info().Stuck != 2 {
		t.Errorf("state %s stuck %d", d.Health.State(), d.Health.Info().Stuck)
	}
	// After the limit the drive stays down for the life of the helper.
	if _, err := d.WriteFile(filepath.Join(dir, "y"), []byte("d")); !errors.Is(err, ErrDriveDown) {
		t.Errorf("after the limit: %v", err)
	}
	if err := d.Stat(dir); !errors.Is(err, ErrDriveDown) {
		t.Errorf("stat after the limit: %v", err)
	}
	if d.Health.ProbeDelay() != 0 {
		t.Error("no more probes once the drive is given up")
	}
}

func TestDriveErrorsAreRecorded(t *testing.T) {
	fs := newFakeFS()
	fs.failWith = errors.New("boom")
	d := testDrive(fs, nil)
	defer d.Close()
	if _, err := d.WriteFile(filepath.Join(t.TempDir(), "z"), []byte("d")); err == nil || d.Health.Info().LastErr == "" {
		t.Errorf("%v / %q", err, d.Health.Info().LastErr)
	}
	if err := d.Stat(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("stat of a missing path succeeded")
	}
	if _, err := d.ReadSmall(filepath.Join(t.TempDir(), "missing"), 10); err == nil {
		t.Error("read of a missing file succeeded")
	}
}

func TestDriveSlowState(t *testing.T) {
	h := newHealth(32 << 10)
	for i := 0; i < 10; i++ {
		h.wrote(1000, time.Second, time.Second, time.Second) // 1 KB/s
	}
	if h.State() != StateSlow {
		t.Errorf("state %s", h.State())
	}
	for i := 0; i < 20; i++ {
		h.wrote(10<<20, 10*time.Millisecond, time.Second, 10*time.Millisecond)
	}
	if h.State() != StateOK {
		t.Errorf("state %s", h.State())
	}
}
