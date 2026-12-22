//go:build windows

package edge

// Path is the automation path that serves an Edge task.
type Path string

const (
	// PathEdgeAI drives Edge over the DevTools Protocol (the edgeai plugin):
	// page DOM, tabs and web apps. It cannot see browser UI or native dialogs.
	PathEdgeAI Path = "edgeai"
	// PathNative drives Edge as a Windows app (UI Automation plus posted
	// input): browser chrome, popups and dialogs, and a degraded page read.
	PathNative Path = "native"
)

// Action is what a task needs to do in Edge.
type Action string

const (
	ActionReadPage    Action = "read_page"    // page text or DOM
	ActionEvalJS      Action = "eval_js"      // run JavaScript in the page
	ActionClickWeb    Action = "click_web"    // click an element in the page
	ActionBrowserUI   Action = "browser_ui"   // tabs, address bar, menus
	ActionDialog      Action = "dialog"       // modal prompt (JS, permission)
	ActionNetworkAuth Action = "network_auth" // HTTP auth / certificate prompt
)

// Route decides which path serves an action and why. Native automation is the
// fallback for every action: it is the only path that can see browser UI and
// native dialogs, and it works without the edgeai plugin.
func Route(a Action, edgeaiAvailable bool) (Path, string) {
	switch a {
	case ActionEvalJS, ActionClickWeb:
		if edgeaiAvailable {
			return PathEdgeAI, "page DOM work goes through edgeai (CDP)"
		}
		return PathNative, "edgeai is not available; drive the page through UI Automation"
	case ActionReadPage:
		if edgeaiAvailable {
			return PathEdgeAI, "reading the page is cheapest over CDP"
		}
		return PathNative, "edgeai is not available; read the UIA document"
	case ActionBrowserUI:
		return PathNative, "browser chrome is not exposed to CDP"
	case ActionDialog, ActionNetworkAuth:
		return PathNative, "modal and sign-in prompts are browser UI, not page DOM"
	}
	return PathNative, "unknown action: native automation is the safe default"
}
