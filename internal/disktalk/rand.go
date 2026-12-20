package disktalk

import "crypto/rand"

func rand_Read(b []byte) (int, error) { return rand.Read(b) }
