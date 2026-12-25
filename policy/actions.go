package policy

// The vocabulary of a policy's lines (DESIGN_policy.md, sections 3 and 4):
// every action a line may name, each filed under one level, and the types of
// object a line may name.

// actions are the actions a line may name, each under its level: every route
// of the client API by the action it is decided as, at the level the route
// names next to it (api/routes.go; a test there holds the two equal), the
// actions a handler decides inside a route: a machine action's kind
// (checkFolder, makeFolder, listFolder), the vendor call of a models list
// (refreshModels) and the person's own shell line (runShell); and box, a turn
// with no box, which the queue decides as the turn starts (BoxAsk). use is not here: it is filed under the
// level of the call (Use).
var actions = map[string]Level{
	"callContext":        Read,
	"callPiece":          Read,
	"checkPackage":       Read,
	"folderHomeFiles":    Read,
	"getAgent":           Read,
	"getCommand":         Read,
	"getInstructions":    Read,
	"getIntegration":     Read,
	"getMachineAction":   Read,
	"getMessage":         Read,
	"getPackage":         Read,
	"getPermissions":     Read,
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
	"listApprovals":      Read,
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
	"turnChanges":        Read,
	"turnContext":        Read,
	"turnDiff":           Read,
	"turnProcesses":      Read,
	"turnRecord":         Read,
	"turnTools":          Read,
	"workspaceChanges":   Read,
	"workspaceOutcome":   Read,

	"applyWorkspace":  Write,
	"askUpdate":       Write,
	"checkFolder":     Write,
	"createSession":   Write,
	"createWorkspace": Write,
	"listFolder":      Write,
	"makeFolder":      Write,
	"refreshModels":   Write,
	"registerOn":      Write,
	"runCommand":      Write,
	"startTurn":       Write,
	"stopCommand":     Write,
	"stopTurn":        Write,
	"updateSession":   Write,
	"updateWorkspace": Write,
	"writeEvent":      Write,

	"closeWorkspace":   Delete,
	"discardWorkspace": Delete,
	"removeOn":         Delete,
	"withdrawMessage":  Delete,

	"addTool":             Permissions,
	"box":                 Permissions,
	"approveMachine":      Permissions,
	"createAgent":         Permissions,
	"createIntegration":   Permissions,
	"createKey":           Permissions,
	"decideApproval":      Permissions,
	"getKey":              Permissions,
	"listKeys":            Permissions,
	"listSecrets":         Permissions,
	"listSubscriptions":   Permissions,
	"newSignInCode":       Permissions,
	"patchPermissions":    Permissions,
	"putInstructions":     Permissions,
	"putPermissions":      Permissions,
	"refuseMachine":       Permissions,
	"removeAgent":         Permissions,
	"removeAnthropicKey":  Permissions,
	"removeGeminiKey":     Permissions,
	"removeIntegration":   Permissions,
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
	"setOpenAIKey":        Permissions,
	"setOpenRouterKey":    Permissions,
	"setSecret":           Permissions,
	"setTurnsAtOnce":      Permissions,
	"setXaiKey":           Permissions,
	"signIn":              Permissions,
	"updateAgent":         Permissions,
	"updateKey":           Permissions,
}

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
	Box         = "Box"
)

// ResourceTypes are the types a line's object names.
var ResourceTypes = []string{Agent, Session, KeyType, Integration, Model, Folder, Box}
