package settings

// Providers are the person's custom OpenAI-compatible model providers, one
// named row each: an OpenCode agent's access kind (see harness.Provider) that
// turns reach by a base URL and, when one is set, a key control's relay adds.
// They are the only setting that is not a policy or an instruction: each is
// its own row, added and removed on its own, and each change is one
// transaction with its settings.changed event, as agents rows are.
//
// The row holds the config, never a key: base URL, label and the models last
// fetched (or the person's own list). The key is the secret model/<name> of
// control's secret store, set with PUT /api/v0/secrets/model/<name>, and is
// optional (an Ollama or LM Studio provider needs none). The runner never
// reads the row's models from here and never holds a key: it learns the
// providers from the settings snapshot (RunnerSettings.Providers) and control
// fetches the models and adds the key.

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// SettingProviders is the setting a settings.changed event names when a
// provider is added, changed or removed, with the provider's name as its key.
const SettingProviders = "providers"

// providerPrefix is the settings row's name of one provider: provider.<name>,
// beside the policy. The name is the access kind an agent
// names, so it is small letters, digits, - and _ (credentials.NamePart).
const providerPrefix = "provider."

// providerNamePattern is the shape of a provider name: credentials.NamePart's
// pattern, copied because settings may not import credentials (the package
// rule). The two must stay in step.
const providerNamePattern = `^[a-z0-9][a-z0-9_-]{0,63}$`

// providerName is that pattern as a matcher.
var providerName = regexp.MustCompile(providerNamePattern)

// ErrProviderMissing is a remove of a provider no row holds: not a change,
// and the API answers 404 with it.
var ErrProviderMissing = errors.New("settings: no such provider")

// Invalid is a value the settings store refuses before writing it. It is the
// settings package's own error shape, beside *Error for a reading refusal.
type Invalid struct{ Why string }

func (e *Invalid) Error() string { return e.Why }

// Acting is the settings database written by one actor: each provider change
// it makes names by (Change.By), stored in the same transaction as the
// change, so its settings.changed event names who made it. Reads are the
// database's own.
//
// 0.7.4 keeps the policy read-only; providers are still kept
// and changed through this store, one row at a time.
type Acting struct {
	*DB
	by json.RawMessage
}

// As is d written by the actor by, the record's event.By as JSON.
func (d *DB) As(by json.RawMessage) Acting { return Acting{DB: d, by: by} }

// As is s written by by: the database's own Acting when s is one, else s (a
// runner's remote store, which writes nothing).
func As(s Store, by json.RawMessage) Store {
	if d, ok := s.(*DB); ok {
		return d.As(by)
	}
	return s
}

// Provider is one custom provider as the settings store keeps it and as the
// settings snapshot carries to a runner: its name (the access kind), its label
// for a screen, its API base URL (above /v1, the same shape as
// harness.Provider.URL) and the models it last offered, which control fetched
// or the person listed. It holds no key: that is the secret model/<name>, and
// control never sends it to a runner.
type Provider struct {
	Name   string   `json:"name" doc:"The provider's name, and the access kind an agent names: small letters, digits, - and _, 1 to 64 characters."`
	Label  string   `json:"label" doc:"Its name for a screen, such as Ollama."`
	URL    string   `json:"url" doc:"Its API base, above /v1, such as http://localhost:11434. Calls go to <url>/v1/chat/completions and the list to <url>/v1/models. A provider that has a key must use https; http is only for one with no key."`
	Models []string `json:"models,omitempty" doc:"The models the person listed for it, or the ones control fetched last. Empty: control fetches them from <url>/v1/models, and the person may still name any model id."`
}

// providerRow is one provider as the settings row keeps it: the name is the
// row's key (provider.<name>), not part of the value.
type providerRow struct {
	Label  string   `json:"label"`
	URL    string   `json:"url"`
	Models []string `json:"models,omitempty"`
}

// providerRowOf is e as the row value that holds it under provider.<e.Name>.
func providerRowOf(e Provider) providerRow {
	return providerRow{Label: e.Label, URL: e.URL, Models: e.Models}
}

// namedProvider is one provider row with the name its row key carries.
type namedProvider struct {
	name string
	providerRow
}

// readProviders reads every provider row in q, one read, by the settings
// table. It is called inside one transaction with the rest of the state, so
// the providers belong to the same version as the policy it read. A row that does not read as a provider is left out rather than
// failing the read, so one corrupt row does not hide the rest.
func readProviders(q querier) ([]namedProvider, error) {
	rows, err := q.Query(`SELECT name, value FROM settings WHERE name LIKE 'provider.%' ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("settings: the providers could not be read: %w", err)
	}
	defer rows.Close()
	var out []namedProvider
	for rows.Next() {
		var name, raw string
		if err := rows.Scan(&name, &raw); err != nil {
			return nil, fmt.Errorf("settings: the providers could not be read: %w", err)
		}
		var r providerRow
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			// One row that does not read is skipped, not the read: the others
			// are still good, and a corrupt row is a provider the person can
			// remove, not a settings database that cannot be read at all.
			continue
		}
		out = append(out, namedProvider{name: strings.TrimPrefix(name, providerPrefix), providerRow: r})
	}
	return out, rows.Err()
}

// providerRowOf reads one provider row by name, false when there is none.
func getProvider(q querier, name string) (Provider, bool, error) {
	var raw string
	err := q.QueryRow(`SELECT value FROM settings WHERE name = ?`, providerPrefix+name).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return Provider{}, false, nil
	}
	if err != nil {
		return Provider{}, false, fmt.Errorf("settings: the provider %s could not be read: %w", name, err)
	}
	var r providerRow
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		// The row exists but its value does not read as a provider: it is
		// still present, so RemoveProvider can delete it. Only a name with
		// no row at all is ErrProviderMissing.
		return Provider{}, true, nil
	}
	return Provider{Name: name, Label: r.Label, URL: r.URL, Models: r.Models}, true, nil
}

// Providers are the person's custom providers, name order. A database with
// none reads an empty list, not nil, so a client can range it.
func (d *DB) Providers() ([]Provider, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	rows, err := readProviders(d.db)
	if err != nil {
		return nil, err
	}
	out := make([]Provider, 0, len(rows))
	for _, r := range rows {
		out = append(out, Provider{Name: r.name, Label: r.Label, URL: r.URL, Models: r.Models})
	}
	return out, nil
}

// CheckProvider says why e cannot be one, or "" when it can: a valid name, a
// label that is one line of text, and a URL that is http or https and has a
// host. It is the store's own check, so the API can answer before it writes
// with the same words the store would refuse with. The URL is forwarded to,
// never a secret, so it is not hidden; a name a key already has is refused,
// so one provider cannot take another's key. Whether a provider has a key is
// the secret store's fact, so the API refuses http for a keyed provider.
func CheckProvider(e Provider) error { return checkProvider(e) }

// IsValidProviderName says name is a provider name: the access kind an agent
// names, and not a model key's name, which is reserved to that key.
func IsValidProviderName(name string) bool { return validProviderName(name) }

// reservedProviderNames are the model keys' names (credentials.KeyNames),
// which a provider may not take: one name is one thing, and a key keeps its
// own. Copied from credentials.KeyNames for the same reason as the shape.
var reservedProviderNames = map[string]bool{
	"openrouter":   true,
	"anthropic":    true,
	"openai":       true,
	"gemini":       true,
	"xai":          true,
	"subscription": true,
}

// validProviderName says name is a provider name: the access kind an agent
// names, so the shape above, and not a name that is already a model key's,
// which is reserved to that key.
func validProviderName(name string) bool {
	return providerName.MatchString(name) && !reservedProviderNames[name]
}

// checkProvider says why e cannot be one, or "" when it can.
func checkProvider(e Provider) error {
	if !validProviderName(e.Name) {
		return &Invalid{Why: "provider name must match " + providerNamePattern + " and not be a model key's name"}
	}
	label := strings.TrimSpace(e.Label)
	if label == "" {
		return &Invalid{Why: "provider label must not be empty"}
	}
	if strings.ContainsAny(label, "\r\n") {
		return &Invalid{Why: "provider label must not contain a line break"}
	}
	u, err := url.Parse(strings.TrimSpace(e.URL))
	if err != nil {
		return &Invalid{Why: "provider url is not a URL"}
	}
	if u.User != nil {
		return &Invalid{Why: "provider url must not contain userinfo"}
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return &Invalid{Why: "provider url scheme must be http or https"}
	}
	if u.Host == "" {
		return &Invalid{Why: "provider url must have a host"}
	}
	return nil
}

// SetProvider stores one provider, replacing any with the same name, and its
// change with the name as key. It is the change made by w's actor.
func (w Acting) SetProvider(e Provider) error {
	if err := checkProvider(e); err != nil {
		return err
	}
	d := w.DB
	_, err := w.change(func(tx *sql.Tx, _ state) ([]Change, error) {
		if err := putProvider(tx, e, d.now()); err != nil {
			return nil, err
		}
		return []Change{{Setting: SettingProviders, Keys: []string{e.Name}}}, nil
	})
	return err
}

// SetProvider is DB.SetProvider, its change made by the default actor.
func (d *DB) SetProvider(e Provider) error { return Acting{DB: d}.SetProvider(e) }

// RemoveProvider removes one provider and its change with the name as key. A
// name that is not there is ErrProviderMissing, so removing twice does not
// read as a change; a name that cannot be one is an *Invalid.
func (w Acting) RemoveProvider(name string) error {
	if !validProviderName(name) {
		return &Invalid{Why: "provider name must match " + providerNamePattern + " and not be a model key's name"}
	}
	_, err := w.change(func(tx *sql.Tx, _ state) ([]Change, error) {
		if _, found, err := getProvider(tx, name); err != nil {
			return nil, err
		} else if !found {
			return nil, ErrProviderMissing
		}
		if err := delProvider(tx, name); err != nil {
			return nil, err
		}
		return []Change{{Setting: SettingProviders, Keys: []string{name}}}, nil
	})
	return err
}

// RemoveProvider is DB.RemoveProvider, its change made by the default actor.
func (d *DB) RemoveProvider(name string) error { return Acting{DB: d}.RemoveProvider(name) }

// putProvider stores e under provider.<e.Name>, replacing any row there.
func putProvider(tx *sql.Tx, e Provider, now time.Time) error {
	if err := putSetting(tx, providerPrefix+e.Name, providerRowOf(e), now); err != nil {
		return fmt.Errorf("settings: the provider %s could not be saved: %w", e.Name, err)
	}
	return nil
}

// delProvider removes provider.<name>, doing nothing when it is not there.
func delProvider(tx *sql.Tx, name string) error {
	if _, err := tx.Exec(`DELETE FROM settings WHERE name = ?`, providerPrefix+name); err != nil {
		return fmt.Errorf("settings: the provider %s could not be removed: %w", name, err)
	}
	return nil
}

// putSetting writes one row of the settings table, replacing any row there.
func putSetting(tx *sql.Tx, name string, v any, now time.Time) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO settings(name, value, updated) VALUES (?, ?, ?)
		ON CONFLICT(name) DO UPDATE SET value = excluded.value, updated = excluded.updated`, name, string(b), now.UTC().Format(time.RFC3339Nano))
	return err
}

// change runs f in one transaction with the database's state, and stores each
// change f returns with the next settings version, in the same transaction. f
// returning no changes writes nothing. The changes are then handed to the
// sink. It returns the settings version after the transaction: the last one a
// change made, or the one f read when nothing changed.
func (w Acting) change(f func(tx *sql.Tx, s state) ([]Change, error)) (int64, error) {
	d := w.DB
	d.mu.Lock()
	rev, err := func() (int64, error) {
		tx, err := d.db.Begin()
		if err != nil {
			return 0, fmt.Errorf("settings: %w", err)
		}
		defer tx.Rollback()
		s, err := readState(tx)
		if err != nil {
			return 0, fmt.Errorf("settings: %w", err)
		}
		cs, err := f(tx, s)
		if err != nil || len(cs) == 0 {
			return s.version, err
		}
		for i := range cs {
			cs[i].By = w.by
		}
		if err := addChanges(tx, s.version, cs, d.now()); err != nil {
			return 0, err
		}
		return s.version + int64(len(cs)), tx.Commit()
	}()
	d.mu.Unlock()
	if err != nil {
		return 0, err
	}
	d.Publish()
	return rev, nil
}

// addChanges stores cs as the next versions after version.
func addChanges(tx *sql.Tx, version int64, cs []Change, now time.Time) error {
	for _, c := range cs {
		version++
		if c.Keys == nil {
			c.Keys = []string{}
		}
		keys, _ := json.Marshal(c.Keys)
		if _, err := tx.Exec(`INSERT INTO changes(id, time, setting, keys, file, version, actor) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			newChangeID(), now.UTC().Format(time.RFC3339Nano), c.Setting, string(keys), c.File, version, string(c.By)); err != nil {
			return fmt.Errorf("settings: the change could not be stored: %w", err)
		}
	}
	if _, err := tx.Exec(`UPDATE meta SET value = ? WHERE key = 'version'`, strconv.FormatInt(version, 10)); err != nil {
		return fmt.Errorf("settings: the change could not be stored: %w", err)
	}
	return nil
}

// newChangeID is a change's id, which is its event's id in the record.
func newChangeID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return "evt_" + hex.EncodeToString(b)
}

// Changes are every change stored, oldest first, with whether each is in the
// record yet.
func (d *DB) Changes() (cs []Change, published []bool, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	rows, err := d.db.Query(`SELECT id, time, setting, keys, file, version, published IS NOT NULL, actor FROM changes ORDER BY seq`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var c Change
		var t, keys, by string
		var pub bool
		if err := rows.Scan(&c.ID, &t, &c.Setting, &keys, &c.File, &c.Version, &pub, &by); err != nil {
			return nil, nil, err
		}
		if by != "" {
			c.By = json.RawMessage(by)
		}
		c.Time, _ = time.Parse(time.RFC3339Nano, t)
		_ = json.Unmarshal([]byte(keys), &c.Keys)
		cs = append(cs, c)
		published = append(published, pub)
	}
	return cs, published, rows.Err()
}
