package configv1

import "encoding/json"

// APIVersion is the only document version this package knows.
const APIVersion = "machinarchy.io/config/v1"

// Item types.
const (
	// TypeFile manages one file.
	TypeFile = "file"
	// TypeDirectory manages one directory, never its content.
	TypeDirectory = "directory"
	// TypePackage manages whether one package is installed.
	TypePackage = "package"
	// TypeService manages whether one systemd service runs and is enabled.
	TypeService = "service"
	// TypeUser manages one local user account.
	TypeUser = "user"
	// TypeGroup manages whether one local group exists.
	TypeGroup = "group"
)

// Values of the state of a spec. An omitted state means StatePresent.
const (
	StatePresent = "present"
	StateAbsent  = "absent"
)

// Values of the state of a service spec. An omitted state is not managed.
const (
	StateRunning = "running"
	StateStopped = "stopped"
)

// Defaults of an omitted file or directory spec field. They are applied by the executor and
// never filled into a stored document.
const (
	DefaultOwner      = "root"
	DefaultGroup      = "root"
	DefaultMode       = "0644"
	DefaultSecretMode = "0600"
	// DefaultDirectoryMode is the mode of a directory spec without one.
	DefaultDirectoryMode = "0755"
)

// NamespacePath is the target-key namespace of filesystem paths.
const NamespacePath = "path"

// NamespacePackage is the target-key namespace of package names.
const NamespacePackage = "package"

// NamespaceService is the target-key namespace of service unit names.
const NamespaceService = "service"

// NamespaceUser is the target-key namespace of user names.
const NamespaceUser = "user"

// NamespaceGroup is the target-key namespace of group names.
const NamespaceGroup = "group"

// Bounds of a document and its fields.
const (
	// MaxSubmittedBytes bounds the submitted text.
	MaxSubmittedBytes = 256 << 10
	// MaxCanonicalBytes bounds the canonical document. The caller that
	// canonicalizes checks it.
	MaxCanonicalBytes = 48 << 10
	// MaxDepth bounds nested objects and arrays; the document object is 1.
	MaxDepth = 10
	MaxItems = 100
	// MaxContentBytes bounds the inline content of one item.
	MaxContentBytes = 32 << 10
	MaxPathBytes    = 4096
	MaxItemIDLength = 63
	// MaxSecretVersion is the largest integer JSON numbers carry exactly.
	MaxSecretVersion = 1<<53 - 1
	// MaxErrors bounds the errors of one result.
	MaxErrors = 50
)

// Document is one revision's items, in the order of observation and apply.
type Document struct {
	APIVersion string `json:"apiVersion"`
	Items      []Item `json:"items"`
}

// Item is one piece of desired state. Spec is checked by the rules of Type.
type Item struct {
	ID   string          `json:"id"`
	Type string          `json:"type"`
	Spec json.RawMessage `json:"spec"`
	// Requires lists the ids of items of this document that run before this
	// one and must not have failed (ADR-084).
	Requires []string `json:"requires,omitempty"`
}

// FileSpec is the spec of a file item. A nil field was omitted.
type FileSpec struct {
	Path        string       `json:"path"`
	State       *string      `json:"state,omitempty"`
	Content     *string      `json:"content,omitempty"`
	ContentFrom *ContentFrom `json:"contentFrom,omitempty"`
	Owner       *string      `json:"owner,omitempty"`
	Group       *string      `json:"group,omitempty"`
	Mode        *string      `json:"mode,omitempty"`
}

// DirectorySpec is the spec of a directory item. A nil field was omitted.
type DirectorySpec struct {
	Path  string  `json:"path"`
	State *string `json:"state,omitempty"`
	Owner *string `json:"owner,omitempty"`
	Group *string `json:"group,omitempty"`
	Mode  *string `json:"mode,omitempty"`
}

// PackageSpec is the spec of a package item. A nil field was omitted.
type PackageSpec struct {
	Name  string  `json:"name"`
	State *string `json:"state,omitempty"`
}

// ServiceSpec is the spec of a service item. A nil field is not managed.
type ServiceSpec struct {
	Name    string  `json:"name"`
	State   *string `json:"state,omitempty"`
	Enabled *bool   `json:"enabled,omitempty"`
}

// UserSpec is the spec of a user item. A nil field is not managed; an empty
// Groups list means no supplementary group.
type UserSpec struct {
	Name    string    `json:"name"`
	State   *string   `json:"state,omitempty"`
	UID     *int64    `json:"uid,omitempty"`
	System  *bool     `json:"system,omitempty"`
	Group   *string   `json:"group,omitempty"`
	Groups  *[]string `json:"groups,omitempty"`
	Home    *string   `json:"home,omitempty"`
	Shell   *string   `json:"shell,omitempty"`
	Comment *string   `json:"comment,omitempty"`
}

// GroupSpec is the spec of a group item. A nil field is not managed.
type GroupSpec struct {
	Name   string  `json:"name"`
	State  *string `json:"state,omitempty"`
	GID    *int64  `json:"gid,omitempty"`
	System *bool   `json:"system,omitempty"`
}

// ContentFrom takes a whole field from elsewhere instead of holding a value.
type ContentFrom struct {
	Secret SecretRef `json:"secret"`
}

// SecretRef names one pinned version of a secret. It never holds the value.
type SecretRef struct {
	ID      string `json:"id"`
	Version int64  `json:"version"`
}
