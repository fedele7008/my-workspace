package addon

import (
	"encoding/json"
	"testing"

	"my-workspace/internal/config"
	"my-workspace/pkg/protocol"
)

// TestUIEnv: MW_UI is the compact protocol.UI JSON of the resolved set (D-24).
func TestUIEnv(t *testing.T) {
	none := func(string) string { return "" }
	t.Run("ascii set is exactly the documented text", func(t *testing.T) {
		got := UIEnv(config.ResolveSymbols(config.SymbolsASCII, none))
		want := `{"symbols":{"arrow":"->","ok":"ok","warn":"!","error":"x"}}`
		if got != want {
			t.Errorf("UIEnv(ascii) = %s, want %s", got, want)
		}
	})
	t.Run("unicode set carries the four glyphs", func(t *testing.T) {
		got := UIEnv(config.ResolveSymbols(config.SymbolsUnicode, none))
		var ui protocol.UI
		if err := json.Unmarshal([]byte(got), &ui); err != nil {
			t.Fatalf("not JSON: %v: %s", err, got)
		}
		want := protocol.Symbols{Arrow: "→", OK: "✓", Warn: "!", Error: "✗"}
		if ui.Symbols != want {
			t.Errorf("symbols = %+v, want %+v", ui.Symbols, want)
		}
	})
	t.Run("the glyphs are not escaped", func(t *testing.T) {
		got := UIEnv(config.ResolveSymbols(config.SymbolsUnicode, none))
		want := `{"symbols":{"arrow":"→","ok":"✓","warn":"!","error":"✗"}}`
		if got != want {
			t.Errorf("UIEnv(unicode) = %s, want %s", got, want)
		}
	})
}
