package credentials

// Model keys: the OpenRouter key, each vendor's API key and each provider's
// key. Since step 2 of the secret store (0.7.1) each is the secret
// model/<name> of control's store (ModelKey), set and removed through
// /api/v0/secrets, and used only through Use.
//
// Before, each was kept as <name>.key.json in control's subscriptions folder.
// Nothing reads those files any more, and nothing moves or removes them (no
// migration code before 1.0, his rule of 2026-12-17): the person sets each
// key again. KeyFile still names them, so no turn may edit one (they hold a
// key in plain text until the person removes them).

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// The keys a vendor's API takes, by their names: each is a harness's
// Info.APIKey.Name, and model/<name> is its secret.
const (
	KeyAnthropic = "anthropic"
	KeyOpenAI    = "openai"
	KeyGemini    = "gemini"
	// KeyXAI is the xAI provider's key (harness.Providers).
	KeyXAI = "xai"
)

// KeyNames are every model key's name.
var KeyNames = []string{AccessOpenRouter, KeyAnthropic, KeyOpenAI, KeyGemini, KeyXAI}

// ModelKind is the kind of a model key's secret: model/<name>.
const ModelKind = "model"

// extraKeysMu and extraKeys are the model key names control added for its own
// named providers (a provider's key is the secret model/<name>, and the name
// is not one of KeyNames). They are injected by control (cmd, from its
// settings) and read by ModelKey; the reserved names of KeyNames stay keys
// and can never be provider names, so one name is one thing.
var (
	extraKeysMu sync.RWMutex
	extraKeys   []string
)

// SetExtraModelKeys makes model/<name> a key name for each name in extra, in
// place of the ones set before: the names control's providers have. Nil or
// empty clears them, which is what a store with no provider does. It is safe
// to call at once from many goroutines, and ModelKey reads it under a lock.
func SetExtraModelKeys(extra []string) {
	extraKeysMu.Lock()
	extraKeys = append([]string(nil), extra...)
	extraKeysMu.Unlock()
}

// extraKeyNames is a copy of the injected key names.
func extraKeyNames() []string {
	extraKeysMu.RLock()
	defer extraKeysMu.RUnlock()
	return append([]string(nil), extraKeys...)
}

// ModelKey is the secret of the model key named name (KeyNames and the names
// control injected for its providers), such as model/anthropic.
func ModelKey(name string) (Name, error) {
	if !slices.Contains(KeyNames, name) && !slices.Contains(extraKeyNames(), name) {
		return Name{}, errors.New("credentials: no model key has this name")
	}
	return NameOf(ModelKind, name)
}

// MaxKeyLen bounds a key's length. OpenRouter's are about 73 characters,
// Anthropic's about 108, OpenAI's up to about 170, Gemini's 39.
const MaxKeyLen = 512

// ErrBadKey is a key that cannot be one: empty, too long, or holding a space
// or a control character. Its text never quotes the key.
var ErrBadKey = errors.New("the key must be one line of at most 512 characters with no spaces")

// KeyFile is where a model key was kept before 0.7.1, in the subscriptions
// folder: <name>.key.json. Nothing reads it; it is named only so no turn may
// edit it.
func (s *Subscriptions) KeyFile(name string) (string, error) {
	if !slices.Contains(KeyNames, name) {
		return "", errors.New("credentials: no key is kept by this name")
	}
	return filepath.Join(s.Dir, name+".key.json"), nil
}

// CleanKey is key as pasted, with the spaces and line ends around it
// removed, or ErrBadKey.
func CleanKey(key string) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > MaxKeyLen {
		return "", ErrBadKey
	}
	for _, c := range key {
		if c <= ' ' || c == 0x7f {
			return "", ErrBadKey
		}
	}
	return key, nil
}
