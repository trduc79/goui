package rdpbridge

import (
	"math/rand/v2"
	"time"
)

// The tab under a docked helper's code says hello in another language every
// few seconds: a tab whose word stands still belongs to a helper that froze.
const helloEvery = 2 * time.Second

// Only scripts Segoe UI draws itself: a remote may lack the fonts for others.
var hellos = []string{
	"Hello", "Xin chào", "Bonjour", "Hola", "Ciao", "Hallo", "Olá", "Hej",
	"Ahoj", "Salut", "Merhaba", "Aloha", "Jambo", "Sawubona",
	"Привет", "Γεια σου", "שלום", "مرحبا",
}

// nextHello picks a greeting at random, never prev, so every change shows.
func nextHello(prev string) string {
	i := rand.IntN(len(hellos) - 1)
	if hellos[i] == prev {
		i = len(hellos) - 1
	}
	return hellos[i]
}
