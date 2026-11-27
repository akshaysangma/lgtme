// Package buildinfo holds the app identity and version stamped in at build time.
package buildinfo

// AppName is the single source of truth for the binary, data-directory and
// release-asset names, so a future rename is a one-line change here.
const AppName = "lgtme"

// Repository the binary is released from.
const (
	RepoOwner = "akshaysangma"
	RepoName  = "lgtme"
)

// Set with -ldflags "-X github.com/akshaysangma/lgtme/internal/buildinfo.Version=…".
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
)
