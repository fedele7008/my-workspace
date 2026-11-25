package protocol

// QueryLimit caps a capability request and a capability answer (64 KiB each).
const QueryLimit = 64 << 10

// Exit codes of `my-workspace query`, and of the SDK client's error mapping.
const (
	QueryExitUsage       = 2   // malformed capability, oversize or non-JSON request, nested query
	QueryExitFailed      = 69  // the provider failed or answered badly
	QueryExitConfig      = 78  // config.yaml unusable
	QueryExitUnavailable = 127 // provider not enabled, not found, or does not provide the capability
)

// CapRepoResolve is the repo add-on's capability that maps an absolute path to
// the repo profile containing it.
const CapRepoResolve = "repo.resolve"

// RepoResolveRequest asks which registered repo contains Path (absolute).
type RepoResolveRequest struct {
	Path string `json:"path"`
}

// RepoProfile is the repo add-on's description of one registered checkout.
// Path is absolute; Parent is as stored in repo.yaml. Remote has any password
// (or token) in its userinfo replaced by "***": a consumer never gets a credential.
type RepoProfile struct {
	Alias   string `json:"alias,omitempty"`
	Project string `json:"project,omitempty"`
	Version string `json:"version,omitempty"`
	Parent  string `json:"parent,omitempty"`
	Dir     string `json:"dir,omitempty"`
	Path    string `json:"path,omitempty"`
	Remote  string `json:"remote,omitempty"`
	Ref     string `json:"ref,omitempty"`
	RefType string `json:"ref_type,omitempty"`
}

// RepoResolveResponse answers repo.resolve. Subpath is the slash-separated path
// of the request below the profile's directory, empty at the repository root.
type RepoResolveResponse struct {
	Found   bool         `json:"found"`
	Profile *RepoProfile `json:"profile,omitempty"`
	Subpath string       `json:"subpath,omitempty"`
}

// CapRepoList is the repo add-on's capability that lists every registered repo
// (D-13, D-15, D-17: another add-on offers or rewrites links by repo).
const CapRepoList = "repo.list"

// RepoListRequest is the (empty) request of repo.list: it is always `{}`.
type RepoListRequest struct{}

// RepoListEntry is one registered repo as repo.list reports it. Path is
// absolute. There is no remote field on purpose: a remote URL can carry a
// credential, and a list answer goes to other add-ons.
type RepoListEntry struct {
	Alias   string `json:"alias,omitempty"`
	Dir     string `json:"dir"`
	Project string `json:"project,omitempty"`
	Version string `json:"version,omitempty"`
	Path    string `json:"path"`
}

// RepoListResponse answers repo.list: the repos in repo.yaml file order. When
// the answer would pass QueryLimit it stops at the last whole entry and
// Truncated is true, so a consumer is never handed a cut entry or a silently
// short list.
type RepoListResponse struct {
	Profiles  []RepoListEntry `json:"profiles"`
	Truncated bool            `json:"truncated"`
}
