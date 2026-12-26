package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"xtuiconsole/internal/api"
)

// StateFile is the name of the database inside the data directory.
const StateFile = "state.json"

type profile struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Autostart bool            `json:"autostart"`
	Rev       int             `json:"rev"`
	Config    json.RawMessage `json:"config"`
}

type group struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	URL       string     `json:"url,omitempty"`
	UpdatedAt time.Time  `json:"updatedAt,omitzero"`
	LastError string     `json:"lastError,omitempty"`
	Nodes     []api.Node `json:"nodes"`
}

type state struct {
	Settings api.Settings `json:"settings"`
	Profiles []*profile   `json:"profiles"`
	Groups   []*group     `json:"groups"`
}

func loadState(dir string) (*state, error) {
	st := &state{}
	b, err := os.ReadFile(filepath.Join(dir, StateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, st); err != nil {
		// Never start with an empty state over a damaged file: the next save
		// would destroy whatever could still be recovered by hand.
		return nil, fmt.Errorf("%s is damaged: %w", filepath.Join(dir, StateFile), err)
	}
	return st, nil
}

// save writes the state atomically. The file holds private keys, hence 0600.
func (s *state) save(dir string) error {
	b, err := json.MarshalIndent(s, "", " ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, StateFile+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, StateFile))
}
