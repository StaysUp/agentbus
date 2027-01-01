package run

// The instruction file of a harness that takes no instructions for one run
// (harness.Info.Instructions). A turn in its agent's own home is told the rules
// above its agent's key and its role there: the runner writes them in the file at
// each start, with the agent's memory files and by the same rule
// (homefiles.WriteTexts). In a home that is the person's nothing is written, and
// the turn is told neither.

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/staysup/agentbus/harness"
)

// toldFile is memory with told at the head of the file name, above the text the
// agent's own memory has for that file. A memory file whose path differs from name
// only in the case of its letters is the same file on a Mac, so it is joined too.
func toldFile(memory map[string]string, name, told string) map[string]string {
	out, own := map[string]string{}, ""
	maps.Copy(out, memory)
	for p, text := range memory {
		if strings.EqualFold(p, name) {
			own = text
			delete(out, p)
		}
	}
	out[name] = joinText(told, own)
	return out
}

// readsLess is why the turn does not start when its tool would not read the whole
// instruction file in home, or "": the file alone is more than the tool takes of
// one, or the tool drops it for the other files it reads (harness.Instructions).
func readsLess(i harness.Info, home, folder string) string {
	in := i.Instructions
	if in.Max == 0 {
		return ""
	}
	fi, err := os.Lstat(filepath.Join(home, i.ConfigDir, in.File))
	if err != nil {
		return "the agent's instruction file " + in.File + " could not be read back, so the turn did not start"
	}
	n := fi.Size()
	if n > in.Max {
		return i.Label + " reads at most " + strconv.FormatInt(in.Max, 10) + " bytes of its instruction file " + in.File + ", and this agent's holds " + strconv.FormatInt(n, 10) +
			": the rules of the keys above it, its role, and its own " + in.File + " if it has one. Nothing was cut, so the turn did not start. Shorten one of them, then send again."
	}
	beside := besideBytes(filepath.Join(home, i.ConfigDir), in.BesideInHome, in.Max) + besideBytes(folder, in.BesideInFolder, in.Max)
	if n+beside > in.MaxAll {
		return i.Label + " reads at most " + strconv.FormatInt(in.MaxAll, 10) + " bytes of instruction files together, and leaves out the agent's own first. " + in.File + " in its home holds " + strconv.FormatInt(n, 10) +
			" (the rules of the keys above it, its role, and its own text), and the others it reads, such as the working folder's " + strings.Join(in.BesideInFolder, " and ") + ", " + strconv.FormatInt(beside, 10) +
			". So the turn did not start. Shorten one of them, then send again."
	}
	return ""
}

// besideBytes is how much a tool reads of the files names in dir, at most max of
// each. Only their sizes are asked. One whose size cannot be told, such as a link
// out of dir, counts as max.
func besideBytes(dir string, names []string, max int64) (n int64) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0
	}
	defer root.Close()
	for _, name := range names {
		switch fi, err := root.Stat(name); {
		case err == nil && fi.IsDir(), errors.Is(err, fs.ErrNotExist):
		case err == nil:
			n += min(fi.Size(), max)
		default:
			n += max
		}
	}
	return n
}
