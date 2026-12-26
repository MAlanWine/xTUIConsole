package i18n

import (
	"errors"
	"strings"

	"xtuiconsole/internal/api"
	"xtuiconsole/internal/ipc"
)

// Err describes an error to the user.
func Err(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ipc.ErrNotRunning):
		return T("The service is not running.")
	case errors.Is(err, ipc.ErrDenied):
		return T("The service only accepts administrators. Run this program as administrator (or with sudo).")
	}
	e, ok := errors.AsType[*api.Error](err)
	if !ok {
		return Message(err.Error())
	}
	f := map[string]string{
		api.ErrInvalid:      T("Invalid config: %s"),
		api.ErrXrayMissing:  T("Xray is not available: %s"),
		api.ErrStartFailed:  T("Xray failed to start: %s"),
		api.ErrReverted:     T("The new config failed to start, so the previous one was restored: %s"),
		api.ErrReadOnly:     T("Read-only: %s"),
		api.ErrConflict:     T("Conflict: %s"),
		api.ErrSubscription: T("Subscription update failed: %s"),
	}[e.Code]
	if f == "" {
		return Message(e.Message)
	}
	return strings.Replace(f, "%s", Message(e.Message), 1)
}

// Reason names a config section that cannot be hot-applied.
func Reason(r string) string {
	switch r {
	case "log":
		return T("log settings")
	case "dns":
		return T("DNS settings")
	case "routing.domainStrategy":
		return T("routing domain strategy")
	case "outbounds.default":
		return T("a different default (first) outbound")
	case "inbounds.tun":
		return T("a TUN inbound")
	case "api":
		return T("API settings")
	case api.ReasonHotFailed:
		return T("the hot update was refused by xray")
	case api.ReasonUnknownState:
		return T("an earlier hot update failed half way")
	}
	return r
}

// Result describes the outcome of a config update.
func Result(r string) string {
	switch r {
	case api.ResultSaved:
		return T("Saved.")
	case api.ResultHot:
		return T("Applied without restarting xray.")
	case api.ResultUnchanged:
		return T("Saved; nothing to apply.")
	case api.ResultRestarted:
		return T("Saved; xray was restarted.")
	case api.ResultLater:
		return T("Saved; takes effect after the next restart.")
	case api.ResultNeedsConfirm:
		return T("Not saved: this change needs a restart of xray.")
	}
	return r
}

// State names a profile state.
func State(s string) string {
	switch s {
	case api.Running:
		return T("running")
	case api.Starting:
		return T("starting")
	case api.Restarting:
		return T("restarting")
	case api.Failed:
		return T("failed")
	}
	return T("stopped")
}
