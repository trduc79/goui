package rdpbridge

// Exec operation codes the helper's executor may run. The helper refuses anything
// not registered on its Executor, so these are the complete remote surface of
// the app link. They sit in the same Exec namespace as ExecReadFile and friends.
const (
	// ExecLinkPing answers "pong". It checks the whole link without touching
	// any app.
	ExecLinkPing uint8 = 0x10
	// ExecAppSnapshot returns a compact, read-only UI snapshot of one app window
	// in the helper's session. Argument: "<app>" or "<app> <max elements>".
	ExecAppSnapshot uint8 = 0x20
	// ExecAppList returns the JSON list of app names the helper can snapshot.
	ExecAppList uint8 = 0x21
	// ExecAppAct performs one action in an app window: invoke, select, toggle,
	// expand, setvalue, click, key or type. Argument: JSON {app, action, name,
	// type, nth, value}. Gating of content-changing actions is done by the host.
	ExecAppAct uint8 = 0x22
	// ExecRestart starts a fresh helper process with the same arguments and exits
	// this one after replying. Argument: none.
	ExecRestart uint8 = 0x23
	// ExecTeams runs one read or navigation command of the Teams client in the
	// helper's session, like `goui teams` does locally: status, chats, open, read
	// scroll or snapshot. Argument: JSON {args: [...]}, the arguments of `goui teams`. Sending
	// messages is deliberately not available here.
	ExecTeams uint8 = 0x24
	// ExecPlugin runs one allowlisted command of a plugin installed in the helper's
	// session (edgeai for Microsoft Edge is the built-in one), through the plugin's
	// hub, which is started when it is not running. Argument: JSON {plugin, args}.
	ExecPlugin uint8 = 0x25
	ExecEdge uint8 = 0x25
)
