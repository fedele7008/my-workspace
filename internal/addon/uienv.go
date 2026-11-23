package addon

import (
	"bytes"
	"encoding/json"
	"strings"

	"my-workspace/internal/config"
	"my-workspace/pkg/protocol"
)

// UIEnv renders the resolved symbol set as the compact JSON the core hands an
// add-on in MW_UI (protocol.UI). The glyphs are written as they are, not as
// \u escapes, so a shell script can print them with a plain sed or printf.
func UIEnv(s config.Symbols) string {
	ui := protocol.UI{Symbols: protocol.Symbols{Arrow: s.Arrow, OK: s.OK, Warn: s.Warn, Error: s.Error}}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(ui); err != nil {
		return "{}"
	}
	return strings.TrimSuffix(buf.String(), "\n")
}
