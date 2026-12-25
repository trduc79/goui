package main

import "testing"

func TestHelperRefusal(t *testing.T) {
	mine := helperStamp{ID: 5, Time: 100}
	cases := []struct {
		name   string
		other  helperStamp
		refuse bool
	}{
		{"same build", helperStamp{ID: 5, Time: 100}, true},
		{"newer build", helperStamp{ID: 7, Time: 200}, true},
		{"older build", helperStamp{ID: 7, Time: 50}, false},
		{"unstamped build", helperStamp{}, false},
		{"same commit time", helperStamp{ID: 7, Time: 100}, false},
		{"no commit time", helperStamp{ID: 7}, false},
	}
	for _, c := range cases {
		if err := refusal(mine, c.other); (err != nil) != c.refuse {
			t.Errorf("%s: refusal = %v, want refusal %v", c.name, err, c.refuse)
		}
	}
}

func TestMyStampIsNeverZero(t *testing.T) {
	if myStamp().ID == 0 {
		t.Error("a zero ID means an unstamped helper")
	}
}
