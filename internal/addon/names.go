package addon

import "encoding/json"

// NamesEnv renders the command id to function name map as the compact JSON the
// core hands an add-on in MW_COMMAND_NAMES. json.Marshal sorts map keys, so the
// text is a function of the content. A nil or empty map is "{}".
func NamesEnv(names map[string]string) string {
	if len(names) == 0 {
		return "{}"
	}
	b, err := json.Marshal(names)
	if err != nil {
		return "{}"
	}
	return string(b)
}
