package harness

import "os"

// shell is no agent: a turn of it runs its prompt as one shell command line,
// /bin/sh -c <prompt>, in the turn's folder, and makes no model call. It is
// what run_command runs (plans/DESIGN_one_writer.md section 2): an asked turn
// of it, in a fork of the asker's copy, whose result is the command's exit
// code and the end of its output (Info.NoModel).
//
// Its flags are /bin/sh's own: -c, --, then the line, so a line that starts
// with a dash is a command, not an option (checked with macOS 13's /bin/sh and
// dash on 2026-11-28).
type shell struct{}

// ShellProgram is the program a shell turn starts.
const ShellProgram = "/bin/sh"

func (shell) Info() Info {
	return Info{
		Name:    "shell",
		Label:   "Shell",
		Product: "a POSIX shell at " + ShellProgram,
		Program: ShellProgram,
		NoModel: true,
		Access:  []Access{{Kind: None, Label: "No model"}},
	}
}

// The wires are never used: a shell turn reaches no model.
func (shell) Wire(string) (env, args []string)                   { return nil, nil }
func (shell) WireOpenRouter(OpenRouterWire) (env, args []string) { return nil, nil }
func (shell) WireAPI(APIWire) (env, args []string)               { return nil, nil }
func (shell) WireRelay(string, string) (env, args []string)      { return nil, nil }

// Edit: the command may write its folder, as any process of the runner may.
func (shell) Edit(folders, _ []string) ([]string, string) { return folders, "" }

// OwnInstructions: a command line has no place for instructions.
func (shell) OwnInstructions([]string, string) string {
	return "a shell turn has no place for instructions"
}

// OwnTools is never asked: a shell takes no tool server.
func (shell) OwnTools([]string, string) string { return "" }

func (shell) Native(*os.Root, string) bool { return false }

// Args is -c, -- and the line, as /bin/sh takes a command line.
func (shell) Args(t Turn) []string { return []string{"-c", "--", t.Prompt} }

// ResumeID: a shell turn has no session of its own to continue.
func (shell) ResumeID(_ []byte, current string) string { return current }

// Refuse: a shell turn is decided before it is made (its command rules, at
// the call that asks for it), never by the gateway, which sees no call of it.
func (shell) Refuse(Turn) string { return "" }

// ShellWall: its command runs with no wall of its own.
func (shell) ShellWall(Turn) string { return "" }
