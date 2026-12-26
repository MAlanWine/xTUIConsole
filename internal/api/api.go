// Package api defines the messages exchanged between the configurator (TUI or
// CLI) and the service.
package api

import (
	"encoding/json"
	"time"
)

// Version is the program version; overridden at build time with
// -ldflags "-X xtuiconsole/internal/api.Version=...".
var Version = "0.1.0"

// Protocol is bumped on incompatible changes to the messages below.
const Protocol = 1

// Error codes. Clients translate codes; Message carries the specifics.
const (
	ErrNotFound     = "not_found"
	ErrBadRequest   = "bad_request"
	ErrConflict     = "conflict"
	ErrInvalid      = "invalid_config"
	ErrXrayMissing  = "xray_missing"
	ErrStartFailed  = "start_failed"
	ErrReverted     = "reverted"
	ErrReadOnly     = "read_only"
	ErrSubscription = "subscription_failed"
	ErrInternal     = "internal"
)

// Error is the only error type that crosses the wire.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string { return e.Message }

// Method ties a method name to its request and response types.
type Method[Q, R any] string

type Empty struct{}

type ID struct {
	ID string `json:"id"`
}

var (
	StatusGet   = Method[Empty, Status]("status")
	SettingsGet = Method[Empty, Settings]("settings.get")
	SettingsSet = Method[Settings, Settings]("settings.set")

	ProfileList      = Method[Empty, []Profile]("profile.list")
	ProfileGet       = Method[ID, Profile]("profile.get")
	ProfileCreate    = Method[CreateProfile, Profile]("profile.create")
	ProfileUpdate    = Method[UpdateProfile, UpdateResult]("profile.update")
	ProfileRename    = Method[Rename, Empty]("profile.rename")
	ProfileDelete    = Method[ID, Empty]("profile.delete")
	ProfileAutostart = Method[Autostart, Empty]("profile.autostart")
	ProfileStart     = Method[ID, Empty]("profile.start")
	ProfileStop      = Method[ID, Empty]("profile.stop")
	ProfileRestart   = Method[ID, Empty]("profile.restart")
	ProfileLogs      = Method[LogsRequest, Logs]("profile.logs")
	ProfileLinks     = Method[ID, Links]("profile.links")

	GroupList    = Method[Empty, []Group]("group.list")
	GroupSave    = Method[Group, Group]("group.save")
	GroupDelete  = Method[ID, Empty]("group.delete")
	GroupRefresh = Method[ID, Group]("group.refresh")

	NodeList   = Method[ID, []Node]("node.list")
	NodeAdd    = Method[AddNodes, AddNodesResult]("node.add")
	NodeUpdate = Method[Node, Empty]("node.update")
	NodeDelete = Method[NodeRef, Empty]("node.delete")
)

// Status describes the running service.
type Status struct {
	Version   string `json:"version"`
	Protocol  int    `json:"protocol"`
	Mode      string `json:"mode"` // "service" or "direct"
	PID       int    `json:"pid"`
	DataDir   string `json:"dataDir"`
	XrayPath  string `json:"xrayPath"`
	XrayVer   string `json:"xrayVersion"`
	XrayError string `json:"xrayError,omitempty"`
}

type Settings struct {
	Language string `json:"language"` // "en" or "zh"
	XrayPath string `json:"xrayPath"` // empty: auto detect
	AssetDir string `json:"assetDir"` // empty: xray's default
	IPv4     string `json:"ipv4"`     // empty: ask ifconfig.me
	IPv6     string `json:"ipv6"`
	SubHours int    `json:"subscriptionHours"` // 0: manual refresh only
}

// Profile states.
const (
	Stopped    = "stopped"
	Starting   = "starting"
	Running    = "running"
	Restarting = "restarting" // crashed, waiting to be started again
	Failed     = "failed"
)

type Profile struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Autostart bool            `json:"autostart"`
	Rev       int             `json:"rev"`
	Config    json.RawMessage `json:"config,omitempty"` // only in profile.get
	Inbounds  []Endpoint      `json:"inbounds"`
	Outbounds []Endpoint      `json:"outbounds"`
	Rules     int             `json:"rules"`

	State     string    `json:"state"`
	PID       int       `json:"pid,omitempty"`
	StartedAt time.Time `json:"startedAt,omitzero"`
	API       string    `json:"api,omitempty"`
	LastError string    `json:"lastError,omitempty"`
	Pending   bool      `json:"pending"` // saved config differs from the running one
}

// Endpoint summarises an inbound or outbound.
type Endpoint struct {
	Tag      string `json:"tag"`
	Protocol string `json:"protocol"`
	Address  string `json:"address,omitempty"`
	Chain    string `json:"chain,omitempty"`
}

type CreateProfile struct {
	Name     string          `json:"name"`
	Template string          `json:"template,omitempty"` // client, server or empty; ignored when Config is set
	Config   json.RawMessage `json:"config,omitempty"`
}

// Update modes.
const (
	ModeAuto    = "auto"    // hot-apply, or report needs_confirm without saving
	ModeRestart = "restart" // save and restart if required
	ModeLater   = "later"   // save; leave the running process alone if it needs a restart
	ModeCheck   = "check"   // change nothing, just report what would happen
)

type UpdateProfile struct {
	ID      string          `json:"id"`
	BaseRev int             `json:"baseRev"` // 0 skips the concurrent edit check
	Config  json.RawMessage `json:"config"`
	Mode    string          `json:"mode"`
}

// Update results.
const (
	ResultSaved        = "saved"         // profile is not running
	ResultHot          = "hot"           // applied through the gRPC API
	ResultUnchanged    = "unchanged"     // nothing to apply
	ResultRestarted    = "restarted"     // saved and restarted
	ResultLater        = "later"         // saved, restart pending
	ResultNeedsConfirm = "needs_confirm" // nothing saved; repeat with restart or later
)

type UpdateResult struct {
	Result   string   `json:"result"`
	Rev      int      `json:"rev"`
	Reasons  []string `json:"reasons,omitempty"` // config keys that force a restart
	Detail   string   `json:"detail,omitempty"`  // why a hot update failed
	Warnings []string `json:"warnings,omitempty"`
}

// ReasonHotFailed marks a change that should have been hot but was refused.
const ReasonHotFailed = "hot_failed"

// ReasonUnknownState marks a process left half-updated by a failed hot update.
const ReasonUnknownState = "unknown_state"

type Rename struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Autostart struct {
	ID string `json:"id"`
	On bool   `json:"on"`
}

type LogsRequest struct {
	ID    string `json:"id"`
	After int64  `json:"after"` // return lines with a larger sequence number
}

type Logs struct {
	Last  int64    `json:"last"`
	Lines []string `json:"lines"`
}

type Links struct {
	IPv4     string         `json:"ipv4"`
	IPv6     string         `json:"ipv6"`
	Inbounds []InboundLinks `json:"inbounds"`
}

type InboundLinks struct {
	Tag      string `json:"tag"`
	Protocol string `json:"protocol"`
	Listen   string `json:"listen"`
	Local    bool   `json:"local"` // not reachable from outside
	Error    string `json:"error,omitempty"`
	Users    []Link `json:"users,omitempty"`
}

type Link struct {
	User string `json:"user"`
	V4   string `json:"v4,omitempty"`
	V6   string `json:"v6,omitempty"`
}

// Group is a node group. A group with a URL is a subscription: its nodes are
// read-only and replaced as a whole on refresh.
type Group struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	URL       string    `json:"url,omitempty"`
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
	LastError string    `json:"lastError,omitempty"`
	Count     int       `json:"count"`
}

type Node struct {
	ID       string          `json:"id"`
	GroupID  string          `json:"groupId"`
	Name     string          `json:"name"`
	Outbound json.RawMessage `json:"outbound"`
}

type AddNodes struct {
	GroupID string `json:"groupId"`
	Text    string `json:"text"` // links, base64 or JSON; see xconf.ParseLinks
	Nodes   []Node `json:"nodes,omitempty"`
}

type AddNodesResult struct {
	Added  []Node   `json:"added"`
	Errors []string `json:"errors,omitempty"`
}

type NodeRef struct {
	GroupID string   `json:"groupId"`
	IDs     []string `json:"ids"`
}
