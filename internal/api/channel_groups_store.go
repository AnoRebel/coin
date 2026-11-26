package api

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/anorebel/coin/internal/mls"
)

var (
	errGroupExists   = errors.New("channel group exists")
	errGroupNotFound = errors.New("channel group not found")
)

// channelGroup is the node's view of one channel's group: public member keys
// and the current epoch secret sealed to each member. The node never holds a
// private key or a plaintext epoch secret, so it cannot read channel plaintext.
type channelGroup struct {
	mu  sync.Mutex
	doc mls.Document
}

// groupRegistry maps a channel label to its group. With a directory, documents
// survive a restart; they hold no secrets.
type groupRegistry struct {
	mu      sync.Mutex
	groups  map[string]*channelGroup
	dir     string
	loadErr error
}

func newGroupRegistry(dir string) *groupRegistry {
	r := &groupRegistry{groups: map[string]*channelGroup{}, dir: dir}
	if dir != "" {
		r.loadErr = r.load()
	}
	return r
}

func (r *groupRegistry) get(channel string) (*channelGroup, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.loadErr != nil {
		return nil, r.loadErr
	}
	g, ok := r.groups[channel]
	if !ok {
		return nil, errGroupNotFound
	}
	return g, nil
}

func (r *groupRegistry) put(channel string, g *channelGroup) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.loadErr != nil {
		return r.loadErr
	}
	if _, exists := r.groups[channel]; exists {
		return errGroupExists
	}
	if err := r.save(channel, g.doc); err != nil {
		return err
	}
	r.groups[channel] = g
	return nil
}

// save writes one document atomically: a crash leaves the previous epoch.
func (r *groupRegistry) save(channel string, doc mls.Document) error {
	if r.dir == "" {
		return nil
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(r.dir, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err := temp.Write(raw); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), groupFile(r.dir, channel))
}

func (r *groupRegistry) load() error {
	if err := os.MkdirAll(r.dir, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(r.dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		channel, err := hex.DecodeString(strings.TrimSuffix(name, ".json"))
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(r.dir, name))
		if err != nil {
			return err
		}
		var doc mls.Document
		if err := json.Unmarshal(raw, &doc); err != nil {
			return fmt.Errorf("channel group %q: %w", channel, err)
		}
		if doc.Group != string(channel) {
			return fmt.Errorf("channel group %q: stored under the wrong name", channel)
		}
		if err := mls.ValidateDocument(doc); err != nil {
			return fmt.Errorf("channel group %q: %w", channel, err)
		}
		r.groups[doc.Group] = &channelGroup{doc: doc}
	}
	return nil
}

func groupFile(dir, channel string) string {
	return filepath.Join(dir, hex.EncodeToString([]byte(channel))+".json")
}
