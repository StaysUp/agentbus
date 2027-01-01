package policy

// The vocabulary of a policy's lines (DESIGN_policy.md, sections 3 and 4):
// every action a line may name, each filed under one level, and the types of
// object a line may name.

// actions are the actions a line may name, each under its level: every route
// of the client API by the action it is decided as, at the level the route
// names next to it (api/routes.go; a test there holds the two equal), the
// actions a handler decides inside a route: a machine action's kind
// (checkFolder, makeFolder, listFolder), the vendor call of a models list
// (refreshModels) and the person's own shell line (runShell); the read of what an
// old event says a copy changed (workspaceChanges, api/eventread.go), so a key
// that forbids it reads no such event. use is not here: it is filed under the
// level of the call (Use).
var actions = map[string]Level{
	"callContext":        Read,
	"callPiece":          Read,
	"checkAutomation":    Read,
	"checkPackage":       Read,
	"folderHomeFiles":    Read,
	"getAgent":           Read,
	"getAutomation":      Read,
	"getCommand":         Read,
	"getIntegration":     Read,
	"getMachineAction":   Read,
	"getMessage":         Read,
	"getPackage":         Read,
	"getRun":             Read,
	"getRunner":          Read,
	"getSession":         Read,
	"getSettings":        Read,
	"getTool":            Read,
	"getTurn":            Read,
	"getVersion":         Read,
	"getWorkspace":       Read,
	"integrationGet":     Read,
	"integrationGitGet":  Read,
	"integrationGitPost": Read,
	"integrationPost":    Read,
	"listAgents":         Read,
	"listAutomations":    Read,
	"listCosts":          Read,
	"listFolders":        Read,
	"listHarnesses":      Read,
	"listIntegrations":   Read,
	"listModels":         Read,
	"listOns":            Read,
	"listPackages":       Read,
	"listPlanUsage":      Read,
	"listRunners":        Read,
	"listSessions":       Read,
	"listTools":          Read,
	"listTurns":          Read,
	"listWorkspaces":     Read,
	"mcp":                Read,
	"openapi":            Read,
	"searchSession":      Read,
	"sessionContext":     Read,
	"sessionEvents":      Read,
	"startMachineAction": Read,
	"streamEvents":       Read,
	"turnCalls":          Read,
	"turnContext":        Read,
	"turnProcesses":      Read,
	"turnRecord":         Read,
	"turnTools":          Read,
	"workspaceChanges":   Read,

	"checkFolder":     Write,
	"createSession":   Write,
	"createWorkspace": Write,
	"listFolder":      Write,
	"makeFolder":      Write,
	"refreshModels":   Write,
	"registerOn":      Write,
	"runAutomation":   Write,
	"runCommand":      Write,
	"startTurn":       Write,
	"stopCommand":     Write,
	"stopRun":         Write,
	"stopTurn":        Write,
	"updateSession":   Write,
	"writeEvent":      Write,

	"removeOn":        Delete,
	"withdrawMessage": Delete,

	"addAutomation":       Permissions,
	"addTool":             Permissions,
	"approveMachine":      Permissions,
	"createAgent":         Permissions,
	"createIntegration":   Permissions,
	"createKey":           Permissions,
	"getKey":              Permissions,
	"listKeys":            Permissions,
	"listSecrets":         Permissions,
	"listSubscriptions":   Permissions,
	"newSignInCode":       Permissions,
	"refreshIntegration":  Permissions,
	"removeAgent":         Permissions,
	"removeAnthropicKey":  Permissions,
	"removeAutomation":    Permissions,
	"removeGeminiKey":     Permissions,
	"removeIntegration":   Permissions,
	"removeMachineLabel":  Permissions,
	"removeOpenAIKey":     Permissions,
	"removeOpenRouterKey": Permissions,
	"removeRunner":        Permissions,
	"removeSecret":        Permissions,
	"removeTool":          Permissions,
	"removeXaiKey":        Permissions,
	"revokeKey":           Permissions,
	"runShell":            Permissions,
	"setAnthropicKey":     Permissions,
	"setGeminiKey":        Permissions,
	"setMachineLabel":     Permissions,
	"setOpenAIKey":        Permissions,
	"setOpenRouterKey":    Permissions,
	"setSecret":           Permissions,
	"setTurnsAtOnce":      Permissions,
	"setXaiKey":           Permissions,
	"signIn":              Permissions,
	"updateAgent":         Permissions,
	"updateKey":           Permissions,
}

// retired are the actions and the types of object earlier releases knew and this one
// does not. A line that names one still loads, and matches nothing, as with any word
// that is not known. The words are listed only so a key that holds one can still be
// made and edited: what matches nothing hands nothing down (covered). No name here
// may come back with another meaning.
var retired = map[string]bool{
	"addIntegration":   true,
	"applyWorkspace":   true,
	"askUpdate":        true,
	"box":              true,
	"closeWorkspace":   true,
	"decideApproval":   true,
	"discardWorkspace": true,
	"getInstructions":  true,
	"getPermissions":   true,
	"listApprovals":    true,
	"patchPermissions": true,
	"putInstructions":  true,
	"putPermissions":   true,
	"refuseMachine":    true,
	"turnChanges":      true,
	"turnDiff":         true,
	"updateWorkspace":  true,
	"workspaceOutcome": true,

	"Box": true,
}

// isRetired says word, an action or an object (Type::name), names what is retired.
func isRetired(word string) bool { return retired[typeOf(word)] }

// Use is the one action of an outside thing: an integration, by its tools, its
// HTTP paths and its git; later a model. It has no level of its own: each call is
// filed under the level its package gives it, which the caller of Decide hands in
// (Ask.Level). The routes that carry such calls (integrationGet and the like) are
// actions of their own, at read, as the tool server's is.
const Use = "use"

// useLevels are the levels a call of use can have.
var useLevels = []Level{Read, Write, Delete, Send}

// ActionLevel is the level action is filed under: a level's own word is that
// level, any other a name of the vocabulary. ok is false for use, whose level
// is each call's, and for a word that is none of them.
func ActionLevel(action string) (Level, bool) {
	if l, ok := LevelOf(action); ok {
		return l, true
	}
	l, ok := actions[action]
	return l, ok
}

// knownAction says a line may name action: a level, use, or a name of the
// vocabulary.
func knownAction(action string) bool {
	_, ok := ActionLevel(action)
	return ok || action == Use
}

// levelsOf are the levels an ask of action can have: its own, the four of a
// call for use, and every level for a name the vocabulary does not hold yet,
// since nothing says where it will be filed.
func levelsOf(action string) []Level {
	if action == Use {
		return useLevels
	}
	if l, ok := ActionLevel(action); ok {
		return []Level{l}
	}
	return Levels()
}

// Actions is every action name of the vocabulary with its level, use and the
// levels' words left out.
func Actions() map[string]Level {
	out := make(map[string]Level, len(actions))
	for k, v := range actions {
		out[k] = v
	}
	return out
}

// LevelOf is the level whose word is s, such as read.
func LevelOf(s string) (Level, bool) {
	for _, l := range Levels() {
		if l.String() == s {
			return l, true
		}
	}
	return 0, false
}

// The types of object a line names, as Type::name. A thing inside a session
// (a turn, its events, its calls, an on) has no type of its own: it is
// decided once, on its session. Tools, runners, packages, settings and
// workspaces have none either: only a line with no on matches them.
const (
	Agent       = "Agent"
	Session     = "Session"
	KeyType     = "Key"
	Integration = "Integration"
	Model       = "Model"
	Folder      = "Folder"
	Automation  = "Automation"
)

// Machine is the type of a machine that a key joined. Its maker is asked (Held), and no
// line names one: to every line it is as an untyped object, so it is none of
// ResourceTypes, and sharing one has no shape yet.
const Machine = "Machine"

// ResourceTypes are the types a line's object names: of a thing, or a key's whole Tree.
var ResourceTypes = []string{Agent, Session, KeyType, Integration, Model, Folder, Automation, Tree}
