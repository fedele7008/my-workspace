package protocol

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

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

// TestPickSectionsJSON: Sections cross the wire with their titles, headers and
// items, and a flat request carries no "sections" key, so its JSON is unchanged.
func TestPickSectionsJSON(t *testing.T) {
	req := PickRequest{Title: "rv search", Sections: []PickSection{
		{Title: "review requests", Header: []string{"alias", "id"}, Items: []PickItem{{ID: "r:a", Cells: []string{"a", "#1"}, Search: []string{"a"}}}},
		{Title: "bugs", Header: []string{"bug"}, Items: []PickItem{{ID: "b:X", Cells: []string{"X"}, Search: []string{"X"}, Mark: "*"}}},
	}}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"sections":[{"title":"review requests","header":["alias","id"]`) {
		t.Errorf("json = %s, want a sections array with title and header", body)
	}
	var back PickRequest
	if err := json.Unmarshal(body, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, req) {
		t.Errorf("round trip = %+v, want %+v", back, req)
	}
	flat, err := json.Marshal(PickRequest{Header: []string{"a"}, Items: []PickItem{{ID: "1", Cells: []string{"x"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(flat), "sections") {
		t.Errorf("flat request json = %s, want no sections key", flat)
	}
}
