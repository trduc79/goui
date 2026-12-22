//go:build windows

package envx

import "testing"

func TestExpandPercentUsesTheLayers(t *testing.T) {
	t.Setenv("ENVX_PCT_HOME", `C:\Users\me`)
	if got := expandPercent(`%ENVX_PCT_HOME%\go`, 0); got != `C:\Users\me\go` {
		t.Errorf("expandPercent = %q", got)
	}
	// Windows syntax is %NAME%; $NAME must stay as it is.
	if got := expandPercent(`$ENVX_PCT_HOME`, 0); got != `$ENVX_PCT_HOME` {
		t.Errorf("$ was expanded: %q", got)
	}
	if got := expandPercent(`%ENVX_PCT_NOPE%\x`, 0); got != `%ENVX_PCT_NOPE%\x` {
		t.Errorf("an unknown name changed: %q", got)
	}
}

func TestExpandPercentTerminatesOnSelfReference(t *testing.T) {
	t.Setenv("ENVX_SELF", "%ENVX_SELF%x")
	if got := expandPercent("%ENVX_SELF%", 0); len(got) > 1000 {
		t.Errorf("self reference grew without bound: %d bytes", len(got))
	}
}

func TestExpandPercentTerminatesOnMutualReference(t *testing.T) {
	t.Setenv("ENVX_MUT_A", "%ENVX_MUT_B%")
	t.Setenv("ENVX_MUT_B", "%ENVX_MUT_A%")
	if got := expandPercent("%ENVX_MUT_A%", 0); len(got) > 1000 {
		t.Errorf("mutual reference grew without bound: %d bytes", len(got))
	}
}
