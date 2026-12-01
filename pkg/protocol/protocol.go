// Package protocol is the public contract between the my-workspace core and its
// add-ons (protocol 1). Add-ons never emit shell code: they return typed
// directives and the core validates and renders them for the user's shell.
package protocol

// Version is the protocol version this core and SDK speak.
const Version = 1

// Supported lists the protocol versions the core accepts from an add-on.
var Supported = []int{1}

// Environment variable names (D-01, D-20). They are part of the add-on contract
// and appear in users' scripts, so they never change within protocol 1.
const (
	EnvProtocol      = "MW_PROTOCOL"
	EnvCore          = "MW_CORE"
	EnvCoreVersion   = "MW_CORE_VERSION"
	EnvAddon         = "MW_ADDON"
	EnvCommandID     = "MW_COMMAND_ID"
	EnvShell         = "MW_SHELL"
	EnvConfigDir     = "MW_CONFIG_DIR"
	EnvStateDir      = "MW_STATE_DIR"
	EnvCacheDir      = "MW_CACHE_DIR"
	EnvAddonDir      = "MW_ADDON_DIR"
	EnvAddonConfig   = "MW_ADDON_CONFIG"
	EnvDirectives    = "MW_DIRECTIVES"
	EnvDirectiveFile = "MW_DIRECTIVE_FILE"
	EnvDisable       = "MW_DISABLE"
	// EnvAddonSettings holds the add-on's addons.<name>.settings from config.yaml
	// as a compact JSON object, "{}" when there are none. The core never reads
	// inside it. A manifest must not depend on it: the manifest cache is keyed by
	// the executable's stat, not by settings.
	EnvAddonSettings = "MW_ADDON_SETTINGS"
	// EnvQueryDepth is set to "1" by the core on every provider call it makes for
	// a capability query. A query issued while it is set is refused, so a chained
	// query (A asks B, B asks C) cannot loop.
	EnvQueryDepth = "MW_QUERY_DEPTH"
	// EnvEventDepth is set to "1" by the core on every event handler call it makes
	// for `notify`. A notify issued while it is set is refused, so a handler that
	// notifies again cannot start a loop. It is core owned: an add-on cannot
	// export or unset it.
	EnvEventDepth = "MW_EVENT_DEPTH"
	// EnvCommandNames holds the names of the invoked add-on's own commands as the
	// user's init defines them: a compact JSON object, command id to shell
	// function name ({"jump":"go2","repo":"rp"}). The core sets it on run,
	// __doctor and __complete, never on the __manifest handshake (the manifest
	// cache is keyed by the executable's stat and the names derive from the
	// manifest). Absent, empty or unparsable means "use the manifest defaults":
	// an add-on run by an older core must still print sensible text. Only the core
	// sets it: a value in the user's own environment never reaches the add-on, and
	// an add-on cannot export or unset it.
	EnvCommandNames = "MW_COMMAND_NAMES"
	// EnvUI holds the message symbols the user chose, a compact JSON object
	// {"symbols":{"arrow":"→","ok":"✓","warn":"!","error":"✗"}} resolved by the
	// core from ui.symbols in config.yaml and the locale. It is set on run.
	// Absent or invalid means the unicode set. Like EnvCommandNames it is core
	// owned: the user's own value is dropped and an add-on cannot export it.
	EnvUI = "MW_UI"
)

// Verbs the core sends to an add-on as its first argument.
const (
	VerbManifest = "__manifest"
	VerbInit     = "__init"
	VerbRun      = "run"
	// VerbQuery takes a capability argument: the provider reads one JSON request
	// on stdin and prints one JSON answer on stdout.
	VerbQuery = "__query"
)

// Directive ops.
const (
	OpCd          = "cd"
	OpExport      = "export"
	OpUnset       = "unset"
	OpPathPrepend = "path_prepend"
	OpPathRemove  = "path_remove"
)

// Directive is one neutral shell-state change. Value is a pointer so that an
// export of the empty string is distinguishable from a missing value.
type Directive struct {
	Op    string  `json:"op"`
	Path  string  `json:"path,omitempty"`
	Name  string  `json:"name,omitempty"`
	Value *string `json:"value,omitempty"`
}

// Command declares one command an add-on offers: its id and the default name of
// the shell function the user may rename in config.yaml.
type Command struct {
	ID          string `json:"id"`
	DefaultName string `json:"default_name"`
	Summary     string `json:"summary,omitempty"`
}

// InitSpec declares what the add-on contributes at shell start.
type InitSpec struct {
	Directives []Directive `json:"directives,omitempty"`
	Emit       bool        `json:"emit,omitempty"`
	Inputs     []string    `json:"inputs,omitempty"`
}

// Wrap declares a command the add-on wraps (ADDON-03), such as rbt. The core
// renders a wrapper function for it that falls back to the real command, and, in
// override mode, an escape hatch that reaches the real command without the core
// (the wrap modes live in config under addons.<name>.wraps). Wrap was decoded and
// validated from protocol 1 on, so declaring one needs no version bump.
//
// FailClosed changes what the wrapper does when the core or the add-on cannot
// run (WRAP-04). False, the default, keeps the fallback: the real command runs
// with the arguments unchanged. True makes the wrapper refuse instead, with a
// non-zero status and a line naming the escape hatch, for a wrap that guards
// something (the kube add-on's kubectl guard). The field is additive: a core
// that predates it ignores it, and ParseManifest ignores unknown fields.
type Wrap struct {
	Command    string `json:"command"`
	Summary    string `json:"summary,omitempty"`
	FailClosed bool   `json:"fail_closed,omitempty"`
}

// Manifest is the add-on's answer to the __manifest verb.
type Manifest struct {
	Protocol int       `json:"protocol"`
	Name     string    `json:"name"`
	Version  string    `json:"version"`
	Summary  string    `json:"summary,omitempty"`
	Commands []Command `json:"commands"`
	Init     InitSpec  `json:"init,omitempty"`
	Wraps    []Wrap    `json:"wraps,omitempty"`
	// Provides lists the capabilities this add-on answers to a query, each
	// spelled <name>.<capability> with the add-on's own name as the prefix.
	Provides []string `json:"provides,omitempty"`
	// Events lists the events this add-on wants to hear about, each spelled
	// <sender>.<word> with the sending add-on's name as the prefix (for example
	// "repo.renamed"). The core calls the add-on's __event verb for each of them
	// (see EventRequest). The names use the capability charset, and an entry that
	// does not or is listed twice makes the manifest invalid. It is optional: an
	// absent list means the add-on hears nothing, and an older core ignores the
	// field.
	Events []string `json:"events,omitempty"`
	// Lifecycle lists the lifecycle verbs this add-on answers: any of
	// LifecycleExport, LifecycleImport and LifecycleDoctor. It is optional: an
	// absent list means none, so an add-on that predates it is never sent
	// __export, __import or __doctor. The core ignores values it does not know,
	// so a newer add-on can list more than an older core understands.
	Lifecycle []string `json:"lifecycle,omitempty"`
	// Features lists the optional contract parts this add-on implements: any of
	// FeatureHelp, FeatureComplete and FeatureValidate. Values the core does not
	// know are ignored, so a newer add-on can list more than an older core
	// understands; an absent list means none.
	Features []string `json:"features,omitempty"`
	// Files lists the configuration files the add-on owns, so the core can open
	// them in the user's editor and ask the add-on to validate them afterwards.
	// Paths are relative to MW_CONFIG_DIR; see ConfigFile.
	Files []ConfigFile `json:"files,omitempty"`
	// Settings lists the keys of the add-on's addons.<name>.settings block. It is
	// optional. The core uses it for one thing: when it writes addons.<name> to
	// config.yaml it also writes every declared key, with an empty value for its
	// type, so the user sees each setting that exists. It never reads a value
	// out of config.yaml through it and never validates settings against it. It is
	// a hint: an entry with an invalid key or an unknown type is skipped, never
	// an error. An older core ignores the field.
	Settings []Setting `json:"settings,omitempty"`
	// Prompt declares a prompt segment the core defines as a shell function at
	// init (see PromptSpec). It is optional and additive: an absent prompt means
	// no function, and an older core ignores the field.
	Prompt *PromptSpec `json:"prompt,omitempty"`
}

// PromptKubeconfig is the one prompt kind the core has a template for: the
// active kubeconfig cluster, read from an index of registered clusters.
const PromptKubeconfig = "kubeconfig"

// PromptSpec declares a prompt segment (KUBE-09). An add-on cannot supply shell
// text, so the core renders the function from its own audited template for
// Kind, under the fixed name mw_<add-on name, - as _>_prompt; the add-on only
// names the index file it keeps current. The user puts the function into their
// prompt themselves; init never does.
//
// Kind must be PromptKubeconfig. Index is the index file relative to
// MW_STATE_DIR: a clean relative path under "<add-on name>/" matching
// ^[a-z0-9][a-z0-9._/-]{0,63}$ with no ".." element. ParseManifest refuses
// anything else, because the path is spliced (quoted) into the function.
//
// The kubeconfig index has one line per registered cluster, five fields
// separated by a tab, "-" standing for an empty field (bash and zsh read
// collapses empty tab-separated fields) and the path last:
//
//	name<TAB>prod (0|1)<TAB>color|-<TAB>global (0|1)<TAB>absolute kubeconfig path
//
// global is 1 on the cluster ~/.kube/config points at. The function reads the
// index on every call with shell builtins only, so it never shows a production
// flag that has since been switched on as off, and anything it cannot match is
// shown as an unknown (production) cluster.
type PromptSpec struct {
	Kind  string `json:"kind"`
	Index string `json:"index"`
}

// Setting declares one key of an add-on's settings block: its name, which must
// match ^[a-z][a-z0-9_]{0,63}$ and be unique within the manifest, and its type,
// one of SettingString, SettingBool and SettingList. At most MaxSettings are
// listed. The type only decides the empty value the core writes: "" for a
// string, false for a bool and [] for a list.
//
// Summary (optional, additive within protocol 1) is one short line saying what
// the setting does. The core writes it as the comment of the key's line when it
// adds the key blank (`label: "" # text on the label`, D-30). It must be plain
// text of at most SettingSummaryMax runes without control characters; the core
// drops a summary that is not, and keeps the setting.
type Setting struct {
	Key     string `json:"key"`
	Type    string `json:"type"`
	Summary string `json:"summary,omitempty"`
}

// Setting types, and the most settings one manifest may declare.
const (
	SettingString = "string"
	SettingBool   = "bool"
	SettingList   = "list"
	MaxSettings   = 64
	// SettingSummaryMax is the longest Setting.Summary, in runes, the core writes.
	SettingSummaryMax = 80
)

// InitResponse is the add-on's answer to the __init verb.
type InitResponse struct {
	Directives []Directive `json:"directives"`
}
