package protocol

import "testing"

// WR-06: "no terminal" must be distinguishable from a usage error (cobra and the
// add-on SDK exit 2), a Go panic (exit 2), a generic failure (1), a command that
// could not run (126, 127) and a cancelled pick or signal death (128+n).
func TestPickExitNoTTYIsUnambiguous(t *testing.T) {
	for _, taken := range []int{0, 1, 2, 126, 127, PickExitCancelled} {
		if PickExitNoTTY == taken {
			t.Errorf("PickExitNoTTY = %d collides with an exit status that already means something else", taken)
		}
	}
	if PickExitNoTTY >= 128 {
		t.Errorf("PickExitNoTTY = %d is in the 128+signal range", PickExitNoTTY)
	}
	if PickExitNoTTY != 75 {
		t.Errorf("PickExitNoTTY = %d: add-ons compiled against the old value are affected, change the docs and the SDK together", PickExitNoTTY)
	}
}
