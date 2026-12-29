package run

import (
	"os"
	"path/filepath"
)

// stubWall is a turn's Wall as a stand-in of these tests gets it, with what a
// real box works out for itself: Dir, the new folder of its own files, not
// made yet, and Home, the HOME of the turn's environment.
type stubWall struct {
	Wall
	Dir, Home string
}

// stubBuild is a stand-in for the box: it answers the command line that runs
// in place of argv and the hash of its settings.
type stubBuild func(w stubWall, argv []string) (args []string, settings string, err error)

// stubBox is build as Config.Wall. Its box starts where a real one does, with
// the turn's environment as it is, and its folder goes when it is closed; each
// of more changes it.
func stubBox(build stubBuild, more ...func(b *BuiltWall, w stubWall)) func(Wall, []string, []string) (*BuiltWall, error) {
	if build == nil {
		return nil
	}
	return func(w Wall, env, argv []string) (*BuiltWall, error) {
		files, err := os.MkdirTemp(w.Files, "wall-")
		if err != nil {
			return nil, err
		}
		s := stubWall{Wall: w, Dir: filepath.Join(files, "wall"), Home: envValue(env, "HOME")}
		b := &BuiltWall{Env: env, Dir: w.Folder, Engine: "srt", Version: w.Tested.Version, Close: func() { os.RemoveAll(files) }}
		if b.Args, b.Settings, err = build(s, argv); err != nil {
			b.Close()
			return nil, err
		}
		if w.OwnSpace != "" {
			b.Dir = s.Dir
		}
		for _, m := range more {
			m(b, s)
		}
		return b, nil
	}
}
