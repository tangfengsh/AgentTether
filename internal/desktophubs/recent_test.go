package desktophubs

import (
	"fmt"
	"slices"
	"testing"
)

func TestSwitchBack(t *testing.T) {
	const home, a, b = "https://local.test:8443", "https://one.test", "https://two.test"
	saved := []string{"http://bad.test", "https://bad.test/path", "https://user:pass@bad.test", a + "#pair=secret", a + "?token=x", a, home}
	for _, next := range []string{b, a, home} {
		saved = List(home, next, saved)
	}
	if !slices.Equal(saved, []string{home, a, b}) {
		t.Fatal(saved)
	}
	for i := 0; i < 24; i++ {
		saved = List(home, fmt.Sprintf("https://%d.test", i), saved)
	}
	if len(saved) != 16 || saved[0] != home || saved[1] != "https://23.test" {
		t.Fatal(saved)
	}
}
