package edge

// The root shell helper: systemd starts one root process per connection to its Unix stream socket,
// which only the Edge account can open. The connection is the helper's stdin and stdout:
//
//	picus-edge root-shell
//
// The Edge sends "open <cols> <rows> <seconds> [capture <nonce>]\n" (the last two fields are optional).
// The helper replies "ok <shell>\n" with the pty master via SCM_RIGHTS, or "error <reason>\n".
// For Bash capture it loads its own embedded rcfile and replies "ok-capture <shell>\n".
// Terminal I/O goes over the pty, and the Edge
// keeps the connection open for the life of the shell. The helper ends the session when the shell
// exits, the connection closes, or the time limit runs out, then replies "exit <code>\n" if it can.
//
// RootShellCommand is the subcommand systemd runs, as root, for each connection to RootShellSocket.
const RootShellCommand = "root-shell"

// RootShellSocket is where the installer's picus-edge-rootshell.socket listens (only the
// picus-edge user may connect). A variable so tests can point it elsewhere.
var RootShellSocket = "/run/picus-edge-rootshell.sock"
