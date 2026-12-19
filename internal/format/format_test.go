package format

import "testing"

func TestSpeed(t *testing.T) {
	cases := map[float64]string{0: "—", -3: "—", 4.26: "4.3 t/s", 42.7: "43 t/s", 425: "425 t/s", 1234: "1.2k t/s"}
	for in, want := range cases {
		if got := Speed(in); got != want {
			t.Errorf("Speed(%v) = %q, want %q", in, got, want)
		}
	}
}
