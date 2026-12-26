package platform

import (
	"context"
	"errors"

	"xtuiconsole/internal/api"
	"xtuiconsole/internal/ipc"
)

// Connect finds a running service: the given endpoint if any, otherwise the
// system service, otherwise this user's direct run.
func Connect(ctx context.Context, socket string) (*ipc.Client, api.Status, error) {
	if socket != "" {
		return ipc.Dial(ctx, ipc.Endpoint{Path: socket})
	}
	c, st, err := ipc.Dial(ctx, System().Endpoint)
	if err == nil {
		return c, st, nil
	}
	if c, st, uerr := ipc.Dial(ctx, User().Endpoint); uerr == nil {
		return c, st, nil
	} else if errors.Is(err, ipc.ErrNotRunning) {
		err = uerr
	}
	return nil, api.Status{}, err
}
