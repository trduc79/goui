package disktalk

import "strconv"

func itoa(n int) string { return strconv.Itoa(n) }

func shortErr(err error) string {
	s := err.Error()
	if len(s) > 80 {
		s = s[:80]
	}
	return s
}
