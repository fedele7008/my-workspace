package protocol

// The add-on lifecycle contract (Phase 3): how an add-on hands its state to a
// migration bundle (__export), takes it back on another machine (__import) and
// reports its own health (__doctor). Like the rest of protocol 1 it is additive:
// an add-on opts in through Manifest.Lifecycle, an older core never sends these
// verbs, and no name below changes within protocol 1.

// Lifecycle verbs the core sends to an add-on as its first argument.
//
//   - VerbExport reads one ExportRequest as JSON on stdin and answers one
//     ExportResult as JSON on stdout. The core runs it under the hardened runner:
//     its own process group, a dedicated deadline, and ExportAnswerLimit on
//     stdout. stderr is discarded.
//   - VerbImport is an interactive pass-through call, like `run`: the user's
//     terminal is on descriptors 0, 1 and 2, the core applies no timeout, and the
//     request and the result travel on two extra descriptors named by EnvRequestFD
//     and EnvResultFD (3 and 4). The add-on reads one ImportRequest from the first
//     and writes one ImportResult to the second, then closes it.
//   - VerbDoctor takes no request and answers one DoctorResult as JSON on stdout,
//     under the hardened runner like VerbExport.
//
// A SecretRef never carries a value, only where a secret sits. Its File names a
// file of the same ExportResult, and a "line N" Where is the 1-based line of that
// file's Data as sent, so the core can match it against its own scan of the bytes
// it bundles. An add-on that rewrites a file before sending it computes the line
// from the rewritten bytes, never from its own source file.
const (
	VerbExport = "__export"
	VerbImport = "__import"
	VerbDoctor = "__doctor"
)

// Values of Manifest.Lifecycle.
const (
	LifecycleExport = "export"
	LifecycleImport = "import"
	LifecycleDoctor = "doctor"
)

// Environment names of the lifecycle contract.
const (
	// EnvRequestFD and EnvResultFD hold the numbers (as decimal text) of the
	// inherited descriptors an __import call reads its request from and writes its
	// result to. The core always sets them to 3 and 4.
	EnvRequestFD = "MW_REQUEST_FD"
	EnvResultFD  = "MW_RESULT_FD"
	// EnvBundlePassword is the bundle password a user may pass to the core
	// non-interactively. The core reads it once and unsets it; it is never passed
	// to an add-on or to git.
	EnvBundlePassword = "MW_BUNDLE_PASSWORD"
	// EnvDoctorOnline is set to "1" by `my-workspace doctor --online` on __doctor
	// calls only, and is absent otherwise: the add-on may then use the network for
	// its checks. An add-on that does not know it ignores it. The core then allows
	// the call the larger of core.addon_timeout and 60 seconds. It is never copied
	// from the user's own environment, and an add-on cannot export or unset it.
	EnvDoctorOnline = "MW_DOCTOR_ONLINE"
)

// WorkRootToken stands for the user's work root in a portable path: an add-on
// writes /home/a/work/prod as "{work_root}/prod" and the importing side expands
// it against the target machine's work root.
const WorkRootToken = "{work_root}"

// Limits of the lifecycle calls. They compose: ExportMaxFileBytes is the cap of
// one file, ExportMaxTotalBytes (the binding cap, because ExportMaxFiles times
// ExportMaxFileBytes would exceed it) is the cap of all file data in one answer,
// and the base64 form of that total plus 1 MiB of metadata stays under both
// ExportAnswerLimit and ImportRequestLimit. So any ExportResult the core accepts
// can be handed back to __import unchanged.
const (
	ExportAnswerLimit   = 32 << 20
	ExportMaxFiles      = 64
	ExportMaxFileBytes  = 8 << 20
	ExportMaxTotalBytes = 16 << 20 // the sum of one answer's file Data

	ImportRequestLimit = 40 << 20
	ImportResultLimit  = 1 << 20

	DoctorAnswerLimit = 64 << 10
	DoctorMaxChecks   = 200
	DoctorMaxField    = 500 // runes

	ViewMaxRows    = 10000
	ViewMaxColumns = 16
)

// ExportRequest is what __export reads on stdin. Home is the user's home
// directory on the exporting machine, so the add-on can encode paths (see
// addonsdk.PortablePaths). Trees is set only when the user asked for working
// trees (`export --with-trees`): the add-on then also declares, in
// ExportResult.Trees, the folders the core may pack. Without it an add-on declares
// none.
//
// Extras names optional things the user asked to have in the bundle that are not
// part of an add-on's normal state, such as ExportExtraRbtCookies or
// ExportExtraRbtTokens. An add-on acts on the extras it knows and ignores the
// others, so a newer core can ask for an extra an older add-on has never heard of.
type ExportRequest struct {
	Schema int      `json:"schema"`
	Home   string   `json:"home"`
	Trees  bool     `json:"trees,omitempty"`
	Extras []string `json:"extras,omitempty"`
}

// ExportExtraRbtCookies is the extra `my-workspace export --with-rbt-cookies`
// sends: the rbt add-on then also bundles rbt's login cookie file. Without it no
// cookie ever travels.
const ExportExtraRbtCookies = "rbt-cookies"

// ExportExtraRbtTokens is the extra `my-workspace export --with-rbt-tokens` sends:
// the rbt add-on then sends rbt.yaml with its profiles' api_token values as stored
// and declares each one as a secret. Without it every api_token travels blank, so
// no token ever leaves the machine unless the user asked for it.
const ExportExtraRbtTokens = "rbt-tokens"

// TreeDecl is one working tree an add-on offers for a bundle. The add-on only
// declares it: the core packs the folder itself, so tree data never travels in the
// JSON answer, and it packs only a folder under the user's home or the add-on's
// WorkRoot.
//
//   - ID names the tree for the user (`--with-trees=<id>`) and across a bundle; it
//     is unique over all add-ons and spelled [A-Za-z0-9][A-Za-z0-9._+-]{0,63}.
//   - Label is a short human description, for lists.
//   - Path is the absolute folder on this machine.
//   - Portable is the same folder in portable form ({work_root}/... or ~/...,
//     see addonsdk.PortablePaths), so the importing side can place it.
//   - Note is a short remark shown next to the tree, such as "no remote".
type TreeDecl struct {
	ID       string `json:"id"`
	Label    string `json:"label,omitempty"`
	Path     string `json:"path"`
	Portable string `json:"portable,omitempty"`
	Note     string `json:"note,omitempty"`
}

// TreeTarget says where a tree lives on the importing machine after an add-on's
// merge: ID is a TreeDecl ID listed in ImportRequest.Trees, Path the absolute
// folder that tree is restored into.
type TreeTarget struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

// PayloadFile is one file of an add-on's state. Path is a slash-separated
// relative path inside the add-on's part of the bundle; Data travels as base64.
type PayloadFile struct {
	Path string `json:"path"`
	Mode uint32 `json:"mode,omitempty"`
	Data []byte `json:"data"`
}

// SecretRef says that a secret sits at a place in a payload file. It never holds
// the secret itself.
type SecretRef struct {
	File    string `json:"file"`
	Where   string `json:"where"`
	Kind    string `json:"kind"`
	Subject string `json:"subject"`
}

// View is a table the add-on wants the user to see before a bundle is written.
type View struct {
	Header []string   `json:"header"`
	Rows   [][]string `json:"rows"`
}

// ExportResult is the add-on's answer to __export. WorkRoot, when set, is the
// work root the add-on encoded its paths against.
type ExportResult struct {
	Schema        int           `json:"schema"`
	PayloadSchema int           `json:"payload_schema"`
	Summary       string        `json:"summary"`
	WorkRoot      string        `json:"work_root,omitempty"`
	Files         []PayloadFile `json:"files"`
	Secrets       []SecretRef   `json:"secrets,omitempty"`
	View          *View         `json:"view,omitempty"`
	Warnings      []string      `json:"warnings,omitempty"`
	// Trees are the working trees the add-on offers. It answers with them only
	// when ExportRequest.Trees was set.
	Trees []TreeDecl `json:"trees,omitempty"`
}

// Party describes one side of a migration: the machine the bundle came from or
// the one it is imported on.
type Party struct {
	Home string `json:"home"`
	User string `json:"user"`
	Host string `json:"host"`
}

// ImportRequest is what __import reads on its request descriptor. BackupDir is
// the folder the add-on copies every file into before it changes it; an empty
// BackupDir means the add-on must not change any file.
//
// Trees lists the TreeDecl IDs of this add-on that the core restores from the
// bundle after __import returns. The add-on must not re-clone those, and answers
// ImportResult.Trees with the folder each one lives in after its merge.
type ImportRequest struct {
	Schema           int           `json:"schema"`
	PayloadSchema    int           `json:"payload_schema"`
	Source           Party         `json:"source"`
	Target           Party         `json:"target"`
	WorkRootOverride string        `json:"work_root_override,omitempty"`
	DryRun           bool          `json:"dry_run"`
	Yes              bool          `json:"yes"`
	NoClone          bool          `json:"no_clone"`
	Interactive      bool          `json:"interactive"`
	BackupDir        string        `json:"backup_dir"`
	Files            []PayloadFile `json:"files"`
	Trees            []string      `json:"trees,omitempty"`
}

// Change is one line of an import report. Action is one of add, same, keep,
// clone, skip or fail.
type Change struct {
	Action  string `json:"action"`
	Kind    string `json:"kind"`
	Subject string `json:"subject"`
	Note    string `json:"note,omitempty"`
}

// ImportResult is what __import writes on its result descriptor.
type ImportResult struct {
	Schema   int      `json:"schema"`
	Changes  []Change `json:"changes"`
	Warnings []string `json:"warnings,omitempty"`
	BackedUp []string `json:"backed_up,omitempty"`
	// Trees is where each ImportRequest.Trees ID lives after the merge.
	Trees []TreeTarget `json:"trees,omitempty"`
}

// DoctorCheck is one health check. Status is ok, warn or error; Fix is what the
// user can do about a warn or an error.
type DoctorCheck struct {
	Status  string `json:"status"`
	Message string `json:"message"`
	Fix     string `json:"fix,omitempty"`
}

// DoctorResult is the add-on's answer to __doctor.
type DoctorResult struct {
	Checks []DoctorCheck `json:"checks"`
}
