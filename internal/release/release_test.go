package release

import "testing"

func TestCheckUpgrade(t *testing.T) {
	for _, v := range []struct {
		old, next string
		ok        bool
	}{
		{"0.1.0", "0.2.0", true}, {"1.2.3-dev", "1.2.3", true}, {"1.2.10", "1.2.3", false},
		{"1.2.3", "1.2.3-dev", false}, {"0.2.1", "0.2.1", true}, {"1.0.0", "../../bad", false},
		{"0.2", "0.3.0", false},
	} {
		if (CheckUpgrade(v.old, v.next) == nil) != v.ok {
			t.Fatal(v)
		}
	}
}
