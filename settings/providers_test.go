package settings

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// TestProvidersCRUDAndChangeEvents: add, list in name order, replace one,
// remove one, and the one settings.changed event per change, named by the
// provider and carrying who made it. A remove of a name that is not there is
// ErrProviderMissing and no change.
func TestProvidersCRUDAndChangeEvents(t *testing.T) {
	d := openTestDB(t, t.TempDir())

	ollama := Provider{Name: "ollama", Label: "Ollama", URL: "http://localhost:11434", Models: []string{"llama3"}}
	lm := Provider{Name: "lmstudio", Label: "LM Studio", URL: "https://example.test/v1"}
	if err := d.SetProvider(ollama); err != nil {
		t.Fatalf("set ollama: %v", err)
	}
	if err := d.SetProvider(lm); err != nil {
		t.Fatalf("set lmstudio: %v", err)
	}

	got, err := d.Providers()
	if err != nil {
		t.Fatalf("providers: %v", err)
	}
	if want := []Provider{lm, ollama}; !reflect.DeepEqual(got, want) {
		t.Fatalf("providers = %+v, want %+v (name order)", got, want)
	}

	// Replace ollama: the row is replaced, not added, and the new value reads.
	before, err := d.Snapshot()
	if err != nil {
		t.Fatalf("snapshot before replace: %v", err)
	}
	replaced := ollama
	replaced.Label = "Ollama (local)"
	replaced.Models = []string{"llama3:8b"}
	if err := d.SetProvider(replaced); err != nil {
		t.Fatalf("replace ollama: %v", err)
	}
	got, err = d.Providers()
	if err != nil {
		t.Fatalf("providers after replace: %v", err)
	}
	if want := []Provider{lm, replaced}; !reflect.DeepEqual(got, want) {
		t.Fatalf("providers after replace = %+v, want %+v", got, want)
	}

	// The snapshot carries them with the settings version, and a replace
	// moves that version.
	snap, err := d.Snapshot()
	if err != nil {
		t.Fatalf("snapshot: %v", err)
	}
	if want := []Provider{lm, replaced}; !reflect.DeepEqual(snap.Providers, want) {
		t.Fatalf("snapshot providers = %+v, want %+v", snap.Providers, want)
	}
	if snap.Revision == before.Revision {
		t.Fatalf("a change to the providers did not move the settings version (%d)", before.Revision)
	}

	// Remove: gone, and the list still reads the other one.
	if err := d.RemoveProvider("ollama"); err != nil {
		t.Fatalf("remove ollama: %v", err)
	}
	got, err = d.Providers()
	if err != nil {
		t.Fatalf("providers after remove: %v", err)
	}
	if want := []Provider{lm}; !reflect.DeepEqual(got, want) {
		t.Fatalf("providers after remove = %+v, want %+v", got, want)
	}
	if err := d.RemoveProvider("ollama"); !errors.Is(err, ErrProviderMissing) {
		t.Fatalf("remove a name that is not there: %v, want ErrProviderMissing", err)
	}

	// One event per change, in order, named providers with the name as key:
	// set ollama, set lmstudio, replace ollama, remove ollama.
	changes, _, err := d.Changes()
	if err != nil {
		t.Fatalf("changes: %v", err)
	}
	var gotKeys [][]string
	for _, c := range changes {
		if c.Setting != SettingProviders {
			t.Fatalf("a change that is not a provider: %+v", c)
		}
		gotKeys = append(gotKeys, c.Keys)
	}
	wantKeys := [][]string{{"ollama"}, {"lmstudio"}, {"ollama"}, {"ollama"}}
	if !reflect.DeepEqual(gotKeys, wantKeys) {
		t.Fatalf("provider change keys = %q, want %q", gotKeys, wantKeys)
	}
}

// TestProviderValidation: the name shape and the reserved key names, the
// label, and the URL's scheme and host. Each refusal is an *Invalid, and the
// store refuses with the same words CheckProvider gives.
func TestProviderValidation(t *testing.T) {
	cases := []struct {
		name string
		in   Provider
	}{
		{"reserved xai", Provider{Name: "xai", Label: "XAI", URL: "http://localhost:8000"}},
		{"reserved openai", Provider{Name: "openai", Label: "OpenAI", URL: "https://api.example.test"}},
		{"reserved gemini", Provider{Name: "gemini", Label: "Gemini", URL: "https://example.test"}},
		{"reserved anthropic", Provider{Name: "anthropic", Label: "Anthropic", URL: "https://example.test"}},
		{"reserved openrouter", Provider{Name: "openrouter", Label: "OpenRouter", URL: "https://example.test"}},
		{"upper case", Provider{Name: "Ollama", Label: "Ollama", URL: "http://localhost:11434"}},
		{"space", Provider{Name: "ollama local", Label: "Ollama", URL: "http://localhost:11434"}},
		{"slash", Provider{Name: "oll/ma", Label: "Ollama", URL: "http://localhost:11434"}},
		{"empty label", Provider{Name: "ollama", Label: "   ", URL: "http://localhost:11434"}},
		{"ftp", Provider{Name: "ollama", Label: "Ollama", URL: "ftp://localhost:11434"}},
		{"no scheme", Provider{Name: "ollama", Label: "Ollama", URL: "localhost:11434"}},
		{"no host", Provider{Name: "ollama", Label: "Ollama", URL: "http://"}},
		{"empty url", Provider{Name: "ollama", Label: "Ollama", URL: ""}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checkErr := CheckProvider(tc.in)
			var checkInvalid *Invalid
			if !errors.As(checkErr, &checkInvalid) {
				t.Fatalf("CheckProvider(%+v) = %v, want *Invalid", tc.in, checkErr)
			}
			d := openTestDB(t, t.TempDir())
			storeErr := d.SetProvider(tc.in)
			var storeInvalid *Invalid
			if !errors.As(storeErr, &storeInvalid) {
				t.Fatalf("SetProvider(%+v) = %v, want *Invalid", tc.in, storeErr)
			}
			if checkInvalid.Error() != storeInvalid.Error() {
				t.Errorf("CheckProvider and the store refuse differently:\n check: %q\n store: %q", checkInvalid.Error(), storeInvalid.Error())
			}
		})
	}
}

// TestProviderValidIsAccepted: a name that is an access kind (small letters,
// digits, - and _, 1 to 64) with a label and a URL that check are kept, and
// they read back as stored.
func TestProviderValidIsAccepted(t *testing.T) {
	d := openTestDB(t, t.TempDir())
	for _, e := range []Provider{
		{Name: "a", Label: "A", URL: "http://127.0.0.1:1"},
		{Name: "my-provider_2", Label: "My Provider", URL: "https://example.test/v1"},
		{Name: "0", Label: "Zero", URL: "http://localhost:11434/base"},
	} {
		if err := d.SetProvider(e); err != nil {
			t.Fatalf("set %q: %v", e.Name, err)
		}
		got, err := d.Providers()
		if err != nil {
			t.Fatalf("providers: %v", err)
		}
		found := false
		for _, have := range got {
			if have.Name == e.Name {
				found = true
				if have.Label != e.Label || have.URL != e.URL {
					t.Errorf("%q read back as %+v, want %+v", e.Name, have, e)
				}
			}
		}
		if !found {
			t.Errorf("%q is not in the list", e.Name)
		}
	}
	if !IsValidProviderName("my-provider_2") || IsValidProviderName("xai") || IsValidProviderName("Ollama") {
		t.Error("IsValidProviderName disagrees with the checks")
	}
	// A name of 65 characters is one too long.
	long := strings.Repeat("a", 65)
	if IsValidProviderName(long) {
		t.Errorf("%q is accepted as a provider name, want a refusal", long)
	}
}

// TestRemoveProviderRemovesCorruptRow: a provider row whose value no longer
// reads as JSON still exists and RemoveProvider deletes it; only a name with
// no row at all is ErrProviderMissing.
func TestRemoveProviderRemovesCorruptRow(t *testing.T) {
	d := openTestDB(t, t.TempDir())
	ollama := Provider{Name: "ollama", Label: "Ollama", URL: "http://localhost:11434"}
	if err := d.SetProvider(ollama); err != nil {
		t.Fatalf("set ollama: %v", err)
	}
	// Corrupt the stored value directly.
	if _, err := d.db.Exec(`UPDATE settings SET value = 'not-json' WHERE name = ?`, providerPrefix+"ollama"); err != nil {
		t.Fatalf("corrupt ollama row: %v", err)
	}
	// A corrupt row is still there: it can be removed.
	if err := d.RemoveProvider("ollama"); err != nil {
		t.Fatalf("remove corrupt ollama: %v, want nil", err)
	}
	// Gone now: removing again is ErrProviderMissing.
	if err := d.RemoveProvider("ollama"); !errors.Is(err, ErrProviderMissing) {
		t.Fatalf("remove a name that is not there: %v, want ErrProviderMissing", err)
	}
	// A name that was never set is ErrProviderMissing too.
	if err := d.RemoveProvider("never-existed"); !errors.Is(err, ErrProviderMissing) {
		t.Fatalf("remove never-existed: %v, want ErrProviderMissing", err)
	}
	got, err := d.Providers()
	if err != nil {
		t.Fatalf("providers: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("providers = %+v, want none", got)
	}
}
