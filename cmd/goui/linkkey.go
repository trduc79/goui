package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"goui/internal/envx"
	"goui/internal/rdpbridge"
	"goui/internal/w32"
)

// The link key is made with `goui remote keygen`, carried over the redirected
// clipboard and taken in with `goui remote keyimport`. It lives in the current
// user's environment and is never printed.
//
// A process environment is a snapshot, so a terminal, hub, MCP server or helper
// started before a rotation still holds the old key, and it would win over the
// new user variable. Rotation therefore records a hash of every replaced key
// (not the key), and those values are passed over wherever they turn up.
const (
	userEnvSubkey   = `Environment`
	gouiRegSubkey   = `Software\goui`
	retiredValue    = "LinkKeyRetired"
	maxRetiredKeys  = 32
	retiredHashSalt = "goui-retired-v1"
)

// keyHost is what key setup touches outside this process. Tests replace all of
// it, so they never reach the real registry or clipboard.
type keyHost struct {
	random         io.Reader
	regGet         func(subkey, name string) (string, bool, error)
	regSet         func(subkey, name, value string) error
	regDelete      func(subkey, name string) error
	broadcast      func() error
	copySecret     func(string) error
	readClipboard  func() (string, error)
	clearClipboard func() error
	configured     func() []envx.Found // every configured key, retired ones too
	envFile        string              // the .env next to goui.exe
}

func systemKeyHost() keyHost {
	h := keyHost{
		random:         rand.Reader,
		regGet:         w32.UserRegistryString,
		regSet:         w32.SetUserRegistryString,
		regDelete:      w32.DeleteUserRegistryValue,
		broadcast:      w32.BroadcastEnvironmentChange,
		copySecret:     w32.SetClipboardSecret,
		readClipboard:  w32.ClipboardText,
		clearClipboard: w32.ClearClipboard,
		configured:     func() []envx.Found { return envx.Candidates(linkKeyEnv) },
	}
	if exe, err := os.Executable(); err == nil {
		h.envFile = filepath.Join(filepath.Dir(exe), ".env")
	}
	return h
}

// retiredLinkKeys lists the hashes of rotated-out keys. Tests replace it.
var retiredLinkKeys = func() []string {
	v, _, err := w32.UserRegistryString(gouiRegSubkey, retiredValue)
	if err != nil {
		return nil
	}
	return splitRetired(v)
}

func splitRetired(v string) []string {
	return strings.FieldsFunc(v, func(r rune) bool { return r == ',' })
}

func retiredHash(key []byte) string {
	sum := sha256.Sum256(append([]byte(retiredHashSalt), key...))
	return hex.EncodeToString(sum[:16])
}

// usableLinkKeys drops the values that a rotation replaced. An elevated process
// keeps them all: the list is writable at medium integrity, and striking out the
// process value there would hand the choice to the user's own registry.
func usableLinkKeys(found []envx.Found) []envx.Found {
	if len(found) == 0 {
		return found
	}
	retired := retiredLinkKeys()
	if len(retired) == 0 || onlyTrustedKeySources() {
		return found
	}
	var out []envx.Found
	for _, f := range found {
		if key, err := rdpbridge.ParseLinkKey(f.Value); err == nil && slices.Contains(retired, retiredHash(key)) {
			continue
		}
		out = append(out, f)
	}
	return out
}

// cmdRemoteKey runs `goui remote keygen` and `goui remote keyimport`.
func cmdRemoteKey(sub string, args []string, h keyHost, out io.Writer) error {
	if len(args) != 0 {
		// Not echoed: a key pasted here by mistake must not reach the output.
		return fmt.Errorf("goui remote %s takes no arguments", sub)
	}
	if sub == "keyimport" {
		return keyImport(h, out)
	}
	return keyGen(h, out)
}

func keyGen(h keyHost, out io.Writer) error {
	key := make([]byte, 32)
	if _, err := io.ReadFull(h.random, key); err != nil {
		return fmt.Errorf("generate the link key: %w", err)
	}
	replaced, err := storeLinkKey(h, key, out)
	if err != nil {
		return err
	}
	if replaced {
		fmt.Fprintln(out, "Rotated: the previous link key is replaced and goui no longer uses it on this machine.")
	}
	fmt.Fprintf(out, "%s is set for your Windows user (fingerprint %s).\n", linkKeyEnv, rdpbridge.KeyFingerprint(key))
	if err := h.copySecret(hex.EncodeToString(key)); err != nil {
		return fmt.Errorf("the key is set here but could not be copied to the clipboard: %w; run goui remote keygen again", err)
	}
	fmt.Fprint(out, `The key is on the clipboard (kept out of clipboard history and cloud sync).

Next:
  1. Copy nothing else. On the other machine run:  goui remote keyimport
     Check that it prints the same fingerprint.
  2. Then restart what is still running with the old key (see keyimport's output).
`)
	return nil
}

func keyImport(h keyHost, out io.Writer) error {
	text, err := h.readClipboard()
	if err != nil {
		return fmt.Errorf("read the clipboard: %w; run goui remote keygen on the other machine, with clipboard redirection on", err)
	}
	key, err := rdpbridge.ParseLinkKey(strings.TrimSpace(text))
	if err != nil {
		return errors.New("the clipboard does not hold a link key; run goui remote keygen on the other machine and try again (nothing was changed)")
	}
	replaced, err := storeLinkKey(h, key, out)
	if err != nil {
		return err // the clipboard is kept, so keyimport can be run again
	}
	if replaced {
		fmt.Fprintln(out, "Rotated: the previous link key is replaced and goui no longer uses it on this machine.")
	}
	fmt.Fprintf(out, "%s is set for your Windows user (fingerprint %s). It must match the one keygen printed.\n", linkKeyEnv, rdpbridge.KeyFingerprint(key))
	if err := h.clearClipboard(); err != nil {
		fmt.Fprintf(out, "warning: the clipboard could not be cleared (%v); copy something else now.\n", err)
	} else {
		fmt.Fprintln(out, "The clipboard is cleared. If clipboard history is on here, check it too (Win+V).")
	}
	fmt.Fprint(out, `
Now, on both machines, restart what still runs with the old key:
  - remote session: click Restart on the helper's billboard (or stop and start goui helper serve)
  - this side:      goui remote hub -stop   (the next command starts it again)
                    and restart goui dashboard, radar serve or disk collect if they run
Then check the link:  goui remote ping
`)
	return nil
}

// storeLinkKey makes key the user's link key: it writes and verifies the user
// variable, retires every other configured value and takes the key out of the
// .env next to goui.exe. replaced says a different key was configured before.
func storeLinkKey(h keyHost, key []byte, out io.Writer) (replaced bool, err error) {
	value := hex.EncodeToString(key)
	before := h.configured()
	prev, had, err := h.regGet(userEnvSubkey, linkKeyEnv)
	if err != nil {
		return false, fmt.Errorf("read the user environment: %w (nothing was changed)", err)
	}
	if had {
		before = append(before, envx.Found{Value: prev, Source: envx.SourceUser})
	}

	if err := h.regSet(userEnvSubkey, linkKeyEnv, value); err != nil {
		return false, fmt.Errorf("set the user variable %s: %w", linkKeyEnv, err)
	}
	if got, ok, err := h.regGet(userEnvSubkey, linkKeyEnv); err != nil || !ok || got != value {
		var undo error
		if had {
			undo = h.regSet(userEnvSubkey, linkKeyEnv, prev)
		} else {
			undo = h.regDelete(userEnvSubkey, linkKeyEnv)
		}
		state := "the previous value was put back"
		if undo != nil {
			state = "and the previous value could not be put back"
		}
		return false, fmt.Errorf("the user variable %s did not read back as written; %s", linkKeyEnv, state)
	}

	old, _, err := h.regGet(gouiRegSubkey, retiredValue)
	if err != nil {
		old = ""
	}
	hash := retiredHash(key)
	retired := slices.DeleteFunc(splitRetired(old), func(s string) bool { return s == hash })
	var processStale, machine bool
	for _, f := range before {
		k, err := rdpbridge.ParseLinkKey(f.Value)
		if err != nil {
			continue
		}
		o := retiredHash(k)
		if o == hash {
			continue
		}
		replaced = true
		processStale = processStale || f.Source == envx.SourceProcess
		machine = machine || f.Source == envx.SourceMachine
		if !slices.Contains(retired, o) {
			retired = append(retired, o)
		}
	}
	if len(retired) > maxRetiredKeys {
		retired = retired[len(retired)-maxRetiredKeys:]
	}
	retireErr := h.regSet(gouiRegSubkey, retiredValue, strings.Join(retired, ","))

	if err := h.broadcast(); err != nil {
		fmt.Fprintf(out, "warning: %v; sign out and in if new programs do not see the key.\n", err)
	}

	switch removed, err := removeFromEnvFile(h.envFile, linkKeyEnv); {
	case err != nil:
		fmt.Fprintf(out, "warning: the .env next to goui.exe could not be updated (%v). Remove its %s line: it takes precedence over the user variable.\n", err, linkKeyEnv)
	case removed:
		fmt.Fprintf(out, "Removed the %s line from the .env next to goui.exe (it would override the user variable).\n", linkKeyEnv)
	}

	if retireErr != nil {
		fmt.Fprintf(out, "warning: the old key could not be marked as replaced (%v). Terminals and programs started before now still use it: close them.\n", retireErr)
	} else if processStale {
		fmt.Fprintf(out, "note: this terminal still holds the old %s. goui passes over it; other programs do not, so open a new terminal for them.\n", linkKeyEnv)
	}
	if machine {
		fmt.Fprintf(out, "warning: a machine-wide %s also exists. The user variable wins over it, but other accounts and elevated programs may still use it; have it removed.\n", linkKeyEnv)
	}
	return replaced, nil
}

// removeFromEnvFile drops every line of the .env that sets name, leaving all
// other bytes as they are. Errors carry no path: it may name the user.
func removeFromEnvFile(path, name string) (bool, error) {
	if path == "" {
		return false, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, withoutPath(err)
	}
	text, removed := dropEnvLines(string(b), name)
	if !removed {
		return false, nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".env-*")
	if err != nil {
		return false, withoutPath(err)
	}
	defer os.Remove(tmp.Name()) // gone already after the rename
	_, err = tmp.WriteString(text)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return false, withoutPath(err)
	}
	return true, nil
}

// dropEnvLines matches lines the way dotenv.Parse reads them.
func dropEnvLines(text, name string) (string, bool) {
	const bom = "\ufeff"
	var out strings.Builder
	removed := false
	for _, line := range strings.SplitAfter(text, "\n") {
		s := strings.TrimSpace(strings.TrimPrefix(strings.TrimRight(line, "\r\n"), bom))
		if !strings.HasPrefix(s, "#") {
			s = strings.TrimSpace(strings.TrimPrefix(s, "export "))
			if k, _, ok := strings.Cut(s, "="); ok && strings.TrimSpace(k) == name {
				removed = true
				if strings.HasPrefix(line, bom) {
					out.WriteString(bom)
				}
				continue
			}
		}
		out.WriteString(line)
	}
	return out.String(), removed
}

func withoutPath(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Err
	}
	return err
}
