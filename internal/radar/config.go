package radar

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
)

// Config files are JSON, not YAML: the standard library has no YAML parser, and
// every config file holds only names and times. A file that fails to parse or
// validate is not loaded: the caller keeps the last good value and shows the
// error, which names the line.

// ConfigError is a config file that did not parse, with its line.
type ConfigError struct {
	File string
	Line int
	Err  error
}

func (e *ConfigError) Error() string { return fmt.Sprintf("%s:%d: %v", e.File, e.Line, e.Err) }

// Unwrap returns the JSON error.
func (e *ConfigError) Unwrap() error { return e.Err }

// LoadConfig reads a JSON config into v. A missing file is not an error and
// leaves v alone. On any error v is unchanged (the last good version stays).
func LoadConfig(path string, v any) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Ptr || rv.IsNil() {
		return errors.New("radar: LoadConfig needs a non-nil pointer")
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	tmp := reflect.New(rv.Elem().Type())
	dec := json.NewDecoder(bytes.NewReader(b))
	if err := dec.Decode(tmp.Interface()); err != nil {
		return &ConfigError{File: path, Line: errorLine(b, err), Err: err}
	}
	if dec.More() {
		return &ConfigError{File: path, Line: 1, Err: errors.New("unexpected data after the JSON value")}
	}
	rv.Elem().Set(tmp.Elem())
	return nil
}

// errorLine turns a JSON error's byte offset into a 1-based line.
func errorLine(b []byte, err error) int {
	off := int64(-1)
	var se *json.SyntaxError
	var te *json.UnmarshalTypeError
	switch {
	case errors.As(err, &se):
		off = se.Offset
	case errors.As(err, &te):
		off = te.Offset
	}
	if off < 0 {
		return 1
	}
	if int(off) > len(b) {
		off = int64(len(b))
	}
	return 1 + bytes.Count(b[:off], []byte("\n"))
}

// SaveConfig writes v as indented JSON through a temporary file and a rename: a
// reader sees the old file or the new one, never half of each.
func SaveConfig(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(b, '\n')); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
