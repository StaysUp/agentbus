package run

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/staysup/agentbus/harness"
)

// A turn in its agent's own home has its models cache read through a root on
// the home: a config folder the turn swapped for a link to another agent's
// home is not followed. Before, the root was HOME, or the config folder
// itself when the home is outside HOME, as an agent's home is (review
// t_8d5610b311967422 P2, its exact shape: a relative link to another
// agent's .codex).
func TestAgentHomeModelsCacheStaysInTheHome(t *testing.T) {
	codex, _ := harness.Get("codex")
	i := codex.Info()
	homes := t.TempDir()
	mine, other := filepath.Join(homes, "a_mine"), filepath.Join(homes, "a_other")
	if err := os.MkdirAll(filepath.Join(other, i.ConfigDir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(mine, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", "a_other", i.ConfigDir), filepath.Join(mine, i.ConfigDir)); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + t.TempDir(), i.ConfigEnv + "=" + filepath.Join(mine, i.ConfigDir)}
	p := modelsPlace(i, env, t.TempDir(), mine)
	if r, err := p.open(); err == nil {
		r.Close()
		t.Errorf("the models cache was read through a link out of the agent's home (%+v)", p)
	}
	// Its own config folder there opens.
	os.Remove(filepath.Join(mine, i.ConfigDir))
	if err := os.Mkdir(filepath.Join(mine, i.ConfigDir), 0o700); err != nil {
		t.Fatal(err)
	}
	r, err := modelsPlace(i, env, t.TempDir(), mine).open()
	if err != nil {
		t.Fatalf("the agent's own config folder did not open: %v", err)
	}
	r.Close()
}
