package protocol

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"testing"
)

// TestLifecycleJSONKeys pins the wire spelling of the lifecycle types: add-ons
// written in other languages produce and read exactly these keys.
func TestLifecycleJSONKeys(t *testing.T) {
	cases := []struct {
		name string
		v    any
		want string
	}{
		{"ExportRequest", ExportRequest{Schema: 1, Home: "/h"}, `{"schema":1,"home":"/h"}`},
		{"ExportRequest with extras", ExportRequest{Schema: 1, Home: "/h", Trees: true, Extras: []string{ExportExtraRbtCookies}},
			`{"schema":1,"home":"/h","trees":true,"extras":["rbt-cookies"]}`},
		{"ExportResult", ExportResult{
			Schema: 1, PayloadSchema: 2, Summary: "s", WorkRoot: "/w",
			Files:    []PayloadFile{{Path: "a/b", Mode: 0o600, Data: []byte("hi")}},
			Secrets:  []SecretRef{{File: "a/b", Where: "line 3", Kind: "token", Subject: "x"}},
			View:     &View{Header: []string{"h"}, Rows: [][]string{{"r"}}},
			Warnings: []string{"w"},
		}, `{"schema":1,"payload_schema":2,"summary":"s","work_root":"/w",` +
			`"files":[{"path":"a/b","mode":384,"data":"aGk="}],` +
			`"secrets":[{"file":"a/b","where":"line 3","kind":"token","subject":"x"}],` +
			`"view":{"header":["h"],"rows":[["r"]]},"warnings":["w"]}`},
		{"ExportResult minimal", ExportResult{Schema: 1, Files: []PayloadFile{}},
			`{"schema":1,"payload_schema":0,"summary":"","files":[]}`},
		{"ImportRequest", ImportRequest{
			Schema: 1, PayloadSchema: 2,
			Source: Party{Home: "/a", User: "u", Host: "h"}, Target: Party{Home: "/b", User: "v", Host: "i"},
			WorkRootOverride: "/w", DryRun: true, Yes: true, NoClone: true, Interactive: true,
			BackupDir: "/bk", Files: []PayloadFile{{Path: "p", Data: []byte{}}},
		}, `{"schema":1,"payload_schema":2,` +
			`"source":{"home":"/a","user":"u","host":"h"},"target":{"home":"/b","user":"v","host":"i"},` +
			`"work_root_override":"/w","dry_run":true,"yes":true,"no_clone":true,"interactive":true,` +
			`"backup_dir":"/bk","files":[{"path":"p","data":""}]}`},
		{"ImportResult", ImportResult{
			Schema: 1, Changes: []Change{{Action: "add", Kind: "repo", Subject: "s", Note: "n"}},
			Warnings: []string{"w"}, BackedUp: []string{"b"},
		}, `{"schema":1,"changes":[{"action":"add","kind":"repo","subject":"s","note":"n"}],` +
			`"warnings":["w"],"backed_up":["b"]}`},
		{"DoctorResult", DoctorResult{Checks: []DoctorCheck{{Status: "warn", Message: "m", Fix: "f"}}},
			`{"checks":[{"status":"warn","message":"m","fix":"f"}]}`},
		{"Manifest lifecycle", Manifest{Protocol: 1, Name: "n", Version: "1", Commands: []Command{},
			Lifecycle: []string{LifecycleExport, LifecycleImport, LifecycleDoctor}},
			`{"protocol":1,"name":"n","version":"1","commands":[],"init":{},"lifecycle":["export","import","doctor"]}`},
		{"Manifest without lifecycle", Manifest{Protocol: 1, Name: "n", Version: "1", Commands: []Command{}},
			`{"protocol":1,"name":"n","version":"1","commands":[],"init":{}}`},
	}
	for _, tc := range cases {
		got, err := json.Marshal(tc.v)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if string(got) != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", tc.name, got, tc.want)
		}
	}
}

// TestPayloadFileBase64: file data is base64 on the wire and round-trips every
// byte value.
func TestPayloadFileBase64(t *testing.T) {
	raw := make([]byte, 256)
	for i := range raw {
		raw[i] = byte(i)
	}
	b, err := json.Marshal(PayloadFile{Path: "f", Data: raw})
	if err != nil {
		t.Fatal(err)
	}
	var wire struct{ Data string }
	if err := json.Unmarshal(b, &wire); err != nil || wire.Data != base64.StdEncoding.EncodeToString(raw) {
		t.Fatalf("wire data = %q (%v), want standard base64", wire.Data, err)
	}
	var back PayloadFile
	if err := json.Unmarshal(b, &back); err != nil || !reflect.DeepEqual(back.Data, raw) {
		t.Fatalf("round trip = %v, %v", back.Data, err)
	}
}

// TestLimitsCompose: one contract, no dead zone. Whatever __export answer the
// core accepts, its base64 form plus 1 MiB of metadata fits the answer limit and
// the __import request limit, so the same files can be handed back unchanged.
// Each failing inequality names the two constants it compares.
func TestLimitsCompose(t *testing.T) {
	const metadata = 1 << 20
	encoded := base64.StdEncoding.EncodedLen(ExportMaxTotalBytes) + metadata
	if ExportMaxFileBytes > ExportMaxTotalBytes {
		t.Errorf("ExportMaxFileBytes (%d) > ExportMaxTotalBytes (%d): a single file could never fit", ExportMaxFileBytes, ExportMaxTotalBytes)
	}
	if ExportMaxFiles*ExportMaxFileBytes <= ExportMaxTotalBytes {
		t.Errorf("ExportMaxFiles*ExportMaxFileBytes (%d) <= ExportMaxTotalBytes (%d): the total cap is never binding", ExportMaxFiles*ExportMaxFileBytes, ExportMaxTotalBytes)
	}
	if encoded > ExportAnswerLimit {
		t.Errorf("base64(ExportMaxTotalBytes)+1 MiB (%d) > ExportAnswerLimit (%d): a maximal answer would be cut off", encoded, ExportAnswerLimit)
	}
	if encoded > ImportRequestLimit {
		t.Errorf("base64(ExportMaxTotalBytes)+1 MiB (%d) > ImportRequestLimit (%d): a maximal export could not be imported", encoded, ImportRequestLimit)
	}
	if ImportResultLimit <= 0 || DoctorAnswerLimit <= 0 || DoctorMaxChecks <= 0 || DoctorMaxField <= 0 || ViewMaxRows <= 0 || ViewMaxColumns <= 0 {
		t.Errorf("a limit is not positive")
	}
}
