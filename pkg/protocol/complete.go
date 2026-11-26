package protocol

// The completion, validation and display contract of Phase 03.2 (D-10, D-15,
// D-16, D-24). Like the rest of protocol 1 it is additive: an add-on opts in
// through Manifest.Features and Manifest.Files, an older core never sends these
// verbs, an older add-on never receives them, and no name below changes within
// protocol 1. Add-ons never print shell text: every answer here is data that the
// core sanitises, caps and quotes itself.

// Verbs the core sends to an add-on as its first argument.
//
//   - VerbComplete is `<exe> __complete <cmd-id> -- <words...>`. The words are the
//     arguments after the function name, up to and including the word under the
//     cursor (an empty string for a new word), already dequoted by the core.
//     stdin is /dev/null. The add-on answers one CompleteAnswer as JSON on stdout.
//     The core runs it under the hardened runner with a short deadline (about
//     500 ms) and CompleteAnswerLimit on stdout; stderr is discarded. An answer
//     beyond CompleteMaxCandidates or CompleteMaxField is cut, never relayed raw:
//     the core sanitises every string and renders the shell's own lines itself.
//   - VerbValidate reads one ValidateRequest as JSON on stdin (at most
//     ValidateRequestLimit bytes) and answers one ValidateAnswer as JSON on
//     stdout, under the hardened runner with core.addon_timeout and
//     ValidateAnswerLimit on stdout. At most ValidateMaxProblems problems are
//     shown; the rest are cut.
//   - VerbFill (Phase 04.4, D-32) reads one FillRequest as JSON on stdin (at most
//     FillRequestLimit bytes) and answers one FillAnswer as JSON on stdout, under
//     the hardened runner with core.addon_timeout and FillAnswerLimit on stdout.
//     The core sends it before `config edit <add-on>` opens one of the files the
//     add-on declares, and only to an add-on that lists FeatureFill. The add-on
//     adds every key of that file it knows and that is missing, blank and with a
//     one-line comment, under its own file lock, keeping the user's values,
//     comments and key order, and answers whether it changed the file. It must
//     never change a value that is there, and must leave a file it cannot read
//     or parse as it is (answering a problem instead). A failure only costs one
//     warning: the editor still opens.
const (
	VerbComplete = "__complete"
	VerbValidate = "__validate"
	VerbFill     = "__fill"
)

// Values of Manifest.Features.
const (
	// FeatureHelp: every command accepts -h, --help and help and prints its usage.
	FeatureHelp = "help"
	// FeatureComplete: the add-on answers VerbComplete. The SDK adds it by itself
	// when a Complete handler is set.
	FeatureComplete = "complete"
	// FeatureValidate: the add-on answers VerbValidate. The SDK adds it by itself
	// when a Validate handler is set.
	FeatureValidate = "validate"
	// FeatureFill: the add-on answers VerbFill. The SDK adds it by itself when a
	// Fill handler is set.
	FeatureFill = "fill"
)

// ConfigFile declares one configuration file an add-on owns.
//
// Path is relative to MW_CONFIG_DIR. It must be clean, not absolute, free of
// "..", and not config.yaml (the core's own file); the core rejects a manifest
// that breaks this and re-checks containment before it opens the file. ID matches
// ^[a-z][a-z0-9_-]{0,31}$ and is unique within the manifest; at most MaxConfigFiles
// files are listed.
type ConfigFile struct {
	ID      string `json:"id"`
	Path    string `json:"path"`
	Summary string `json:"summary,omitempty"`
}

// CompleteCandidate is one completion proposal. Value is what the shell inserts
// and Description an optional one-line explanation. Both are data: the core
// strips control characters and cuts each to CompleteMaxField runes.
type CompleteCandidate struct {
	Value       string `json:"value"`
	Description string `json:"description,omitempty"`
}

// CompleteAnswer is the add-on's answer to VerbComplete. NoSpace asks the shell
// not to append a space after a sole match (a directory prefix that continues).
type CompleteAnswer struct {
	Candidates []CompleteCandidate `json:"candidates"`
	NoSpace    bool                `json:"no_space,omitempty"`
}

// ValidateRequest is what the core sends to VerbValidate. Schema is 1. File is
// the ConfigFile id and Path the absolute path the core resolved for it.
type ValidateRequest struct {
	Schema int    `json:"schema"`
	File   string `json:"file"`
	Path   string `json:"path"`
}

// ValidateProblem is one finding; Line is 1-based, 0 when it has no line.
type ValidateProblem struct {
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
}

// ValidateAnswer is the add-on's answer to VerbValidate.
type ValidateAnswer struct {
	OK       bool              `json:"ok"`
	Problems []ValidateProblem `json:"problems,omitempty"`
}

// FillRequest is what the core sends to VerbFill. Schema is 1. File is the
// ConfigFile id and Path the absolute path the core resolved for it (the file
// may not exist yet).
type FillRequest struct {
	Schema int    `json:"schema"`
	File   string `json:"file"`
	Path   string `json:"path"`
}

// FillAnswer is the add-on's answer to VerbFill: Changed is true when it added
// at least one key, and Problems are short notes for the user (for example a
// file it could not parse and so left alone). The core shows at most
// ValidateMaxProblems of them, sanitised, as warnings.
type FillAnswer struct {
	Changed  bool     `json:"changed"`
	Problems []string `json:"problems,omitempty"`
}

// Symbols are the four marks that start the add-on's messages. The core resolves
// them from ui.symbols and the locale (D-24) and hands them over in EnvUI.
type Symbols struct {
	Arrow string `json:"arrow"`
	OK    string `json:"ok"`
	Warn  string `json:"warn"`
	Error string `json:"error"`
}

// UI is the value of EnvUI.
type UI struct {
	Symbols Symbols `json:"symbols"`
}

// Limits of the calls above. They are protocol 1 values.
const (
	CompleteAnswerLimit   = 256 << 10
	CompleteMaxCandidates = 1000
	CompleteMaxField      = 200
	ValidateRequestLimit  = 4 << 10
	ValidateAnswerLimit   = 64 << 10
	ValidateMaxProblems   = 50
	FillRequestLimit      = ValidateRequestLimit
	FillAnswerLimit       = ValidateAnswerLimit
	MaxConfigFiles        = 16
)
