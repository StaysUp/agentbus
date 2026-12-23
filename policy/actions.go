package policy

// The vocabulary of a policy's rules (DESIGN_policy_on_keys.md, sections 2
// and 3): every action a rule may name, each filed under one level, and the
// types of resource a rule may name.

import "strings"

// actions are the actions a rule may name, each under its level: every route
// of the client API by its op, at the level the route names next to it
// (api/routes.go; a test there holds the two equal), and the actions a
// handler decides inside a route: a machine action's kind (checkFolder,
// makeFolder, listFolder), the vendor call of a models list (refreshModels)
// and the person's own shell line (runShell). An outside tool's call is
// tool:<level> (ToolAction), not listed here.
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

	"applyWorkspace":    Write,
	"askUpdate":         Write,
	"checkFolder":       Write,
	"createSession":     Write,
	"createWorkspace":   Write,
	"listFolder":        Write,
	"makeFolder":        Write,
	"refreshModels":     Write,
	"registerOn":        Write,
	"runCommand":        Write,
	"startTurn":         Write,
	"stopCommand":       Write,
	"stopTurn":          Write,
	"updateSession":     Write,
	"updateWorkspace":   Write,
	"uploadSessionFile": Write,
	"writeEvent":        Write,

	"closeWorkspace":   Delete,
	"discardWorkspace": Delete,
	"removeOn":         Delete,
	"withdrawMessage":  Delete,

	"addIntegration":      Permissions,
	"addTool":             Permissions,
	"approveMachine":      Permissions,
	"createAgent":         Permissions,
	"createKey":           Permissions,
	"decideApproval":      Permissions,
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
}

// toolPrefix starts the four actions of an outside tool's call.
const toolPrefix = "tool:"

// ActionLevel is the level action is filed under: a level's own word is that
// level, a tool's action (tool:read, tool:write, tool:send, tool:delete) the
// level it names, and any other a name of the vocabulary. ok is false for a
// word that is none of them.
func ActionLevel(action string) (Level, bool) {
	if l, ok := LevelOf(action); ok {
		return l, true
	}
	if rest, ok := strings.CutPrefix(action, toolPrefix); ok {
		l, ok := LevelOf(rest)
		if !ok || l == Permissions {
			return 0, false
		}
		return l, true
	}
	l, ok := actions[action]
	return l, ok
}

// Actions is every action name of the vocabulary, the tools' four and the
// levels' words left out, with its level.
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

// ResourceTypes are the types a rule's resource names, as Type::name.
var ResourceTypes = []string{"Agent", "Session", "Turn", "Workspace", "Key", "Tool", "Model"}
