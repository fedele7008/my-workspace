package addonsdk

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// DecodeSettings fills v, a pointer to a struct, from raw (Context.Settings).
// The known keys are the json names of v's exported fields. A top-level key v
// does not know yields one warning `addons.<addon>.settings.<key>: unknown key,
// ignored`, in sorted key order, and is otherwise skipped. A known key of the
// wrong type, or a raw value that is not a JSON object, is an error naming
// `addons.<addon>.settings[.<key>]`; neither message repeats a setting's value.
// Empty raw and `{}` mean no settings.
func DecodeSettings(raw json.RawMessage, addon string, v any) (warnings []string, err error) {
	path := "addons." + addon + ".settings"
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() || rv.Elem().Kind() != reflect.Struct {
		return nil, fmt.Errorf("%s: settings target must be a pointer to a struct", path)
	}
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, nil
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil || top == nil {
		return nil, fmt.Errorf("%s: must be a mapping", path)
	}
	known := knownKeys(rv.Elem().Type())
	unknown := make([]string, 0, len(top))
	for k := range top {
		if !known[strings.ToLower(k)] {
			unknown = append(unknown, k)
		}
	}
	sort.Strings(unknown)
	for _, k := range unknown {
		warnings = append(warnings, fmt.Sprintf("%s.%s: unknown key, ignored", path, k))
	}
	if err := json.Unmarshal(raw, v); err != nil {
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) && te.Field != "" {
			return warnings, fmt.Errorf("%s.%s: wrong type", path, te.Field)
		}
		return warnings, fmt.Errorf("%s: wrong type", path)
	}
	return warnings, nil
}

// knownKeys is the set of json names of t's exported fields, following
// encoding/json: a `json:"-"` field is not a key and an untagged field uses its
// Go name. Names are lowered because Unmarshal matches keys case-insensitively.
func knownKeys(t reflect.Type) map[string]bool {
	keys := map[string]bool{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		keys[strings.ToLower(name)] = true
	}
	return keys
}
