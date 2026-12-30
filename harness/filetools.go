package harness

// FileTools are a harness's own tools that write or remove a file they name,
// and how each reads a path (Info.FileTools). The runner's gateway marks a call
// of one that names a path outside the turn's folders (event.ToolOutside). A
// tool not listed is never marked, a shell command among them. Each list was
// read from the tools the harness offered a local stand-in model, and each rule
// from where the file landed, on the version and date in the harness's file.
type FileTools struct {
	Tools []FileTool
	// Home: a path that starts "~/" is under the turn's HOME. Without it "~" is
	// a name like any other.
	Home bool
	// Relative: a relative path starts at the turn's folder. Without it one is
	// not read: the harness refuses it, or reads it from a place only it knows.
	Relative bool
	// FileURL: file:///path is a path too.
	FileURL bool
}

// FileTool is one of them, by its exact name in a tool call.
type FileTool struct {
	Tool string
	// Field is the input's field that holds the path, or the patch. Empty: the
	// whole input is text (a custom tool of the Responses API).
	Field string
	// Holds says what is there.
	Holds PathsIn
}

// PathsIn is how a file tool's input names its paths.
type PathsIn int

const (
	OnePath     PathsIn = iota // the path itself
	PatchPaths                 // a patch, whose headers name them ("*** Add File: a.go")
	ScriptPaths                // JavaScript that hands such patches to tools.apply_patch, read only where plain
)
